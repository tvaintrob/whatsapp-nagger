package messenger

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "modernc.org/sqlite"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"github.com/lizozom/whatsapp-nagger/internal/db"
	"github.com/lizozom/whatsapp-nagger/internal/redact"
)

// groupInfoFn returns the international-format-no-`+` phone numbers of every
// participant in the given group JID, plus the group's display name.
// Abstracted as a function pointer so tests can stub it without going through
// whatsmeow's network call.
type groupInfoFn func(ctx context.Context, jid types.JID) (phones []string, name string, err error)

type WhatsApp struct {
	client        *whatsmeow.Client
	tenantZeroJID types.JID // discovery / pairing target only; runtime gating no longer special-cases this JID
	allowlist     *Allowlist
	groups        *db.GroupStore
	members       *db.MemberStore // used by the DM handler to choose redirect copy
	groupInfo     groupInfoFn     // test seam — defaults to wa.fetchGroupInfo
	incoming      chan Message
	discovery     bool
	paired        bool
	pairCode      string // 8-digit pairing code for web display
}

func NewWhatsApp(dbPath string, tenantZeroJID string, allowlist *Allowlist, groups *db.GroupStore, members *db.MemberStore) (*WhatsApp, error) {
	var gJID types.JID
	discovery := tenantZeroJID == ""
	if !discovery {
		var err error
		gJID, err = types.ParseJID(tenantZeroJID)
		if err != nil {
			return nil, fmt.Errorf("invalid group JID %q: %w", tenantZeroJID, err)
		}
	}

	sqlDB, err := sql.Open("sqlite", fmt.Sprintf("file:%s?_pragma=foreign_keys(1)", dbPath))
	if err != nil {
		return nil, fmt.Errorf("open session db: %w", err)
	}

	container := sqlstore.NewWithDB(sqlDB, "sqlite3", nil)
	if err := container.Upgrade(context.Background()); err != nil {
		// If the session DB is corrupt, delete it and start fresh
		fmt.Fprintf(os.Stderr, "Session DB corrupt (%v), deleting and starting fresh...\n", err)
		sqlDB.Close()
		os.Remove(dbPath)
		sqlDB, err = sql.Open("sqlite", fmt.Sprintf("file:%s?_pragma=foreign_keys(1)", dbPath))
		if err != nil {
			return nil, fmt.Errorf("reopen session db: %w", err)
		}
		container = sqlstore.NewWithDB(sqlDB, "sqlite3", nil)
		if err := container.Upgrade(context.Background()); err != nil {
			return nil, fmt.Errorf("upgrade session store (retry): %w", err)
		}
	}

	device, err := container.GetFirstDevice(context.Background())
	if err != nil {
		return nil, fmt.Errorf("get device: %w", err)
	}

	client := whatsmeow.NewClient(device, nil)

	wa := &WhatsApp{
		client:        client,
		tenantZeroJID: gJID,
		allowlist:     allowlist,
		groups:        groups,
		members:       members,
		incoming:      make(chan Message, 64),
		discovery:     discovery,
		paired:        client.Store.ID != nil,
	}
	wa.groupInfo = wa.fetchGroupInfo

	if discovery {
		fmt.Fprintln(os.Stderr, "Discovery mode: no WHATSAPP_GROUP_JID set. Will print all group messages with JIDs.")
	}

	client.AddEventHandler(wa.handleEvent)

	// HTTP routes are registered externally via RegisterRoutes.
	// The caller (main.go) owns the mux and the listener.

	if !wa.paired {
		// Run phone pairing in background — don't block startup
		go wa.pairWithPhone()
	} else {
		if err := client.Connect(); err != nil {
			return nil, fmt.Errorf("connect: %w", err)
		}
	}

	// Disconnect cleanly on SIGINT/SIGTERM
	go func() {
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt, syscall.SIGTERM)
		<-c
		client.Disconnect()
		os.Exit(0)
	}()

	return wa, nil
}

func (wa *WhatsApp) pairWithPhone() {
	phone := os.Getenv("WHATSAPP_PHONE")
	if phone == "" {
		fmt.Fprintln(os.Stderr, "WHATSAPP_PHONE not set — cannot pair. Set it to your number in international format (e.g. 972501234567)")
		return
	}

	// Need to connect first and wait for QR event before calling PairPhone
	qrChan, err := wa.client.GetQRChannel(context.Background())
	if err != nil {
		fmt.Fprintf(os.Stderr, "QR channel error: %v\n", err)
		return
	}
	if err := wa.client.Connect(); err != nil {
		fmt.Fprintf(os.Stderr, "Connect error: %v\n", err)
		return
	}

	// Wait for first QR event to confirm connection is ready
	firstEvent := <-qrChan
	if firstEvent.Event != "code" {
		fmt.Fprintf(os.Stderr, "Unexpected first event: %s\n", firstEvent.Event)
		return
	}

	code, err := wa.client.PairPhone(context.Background(), phone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
	if err != nil {
		fmt.Fprintf(os.Stderr, "PairPhone error: %v\n", err)
		return
	}

	wa.pairCode = code
	fmt.Fprintf(os.Stderr, "=== PAIRING CODE: %s ===\n", code)
	fmt.Fprintln(os.Stderr, "Enter this code in WhatsApp > Linked Devices > Link with phone number")
	fmt.Fprintf(os.Stderr, "Or visit: https://whatsapp-nagger.fly.dev/pair\n")

	// Wait for remaining QR channel events (will close on success/timeout)
	for item := range qrChan {
		if item.Event == "success" {
			fmt.Fprintln(os.Stderr, "Paired successfully!")
			wa.paired = true
			return
		}
	}
}

func (wa *WhatsApp) handleEvent(evt interface{}) {
	switch v := evt.(type) {
	case *events.PairSuccess:
		fmt.Fprintln(os.Stderr, "Paired successfully!")
		wa.paired = true
	case *events.Connected:
		fmt.Fprintln(os.Stderr, "WhatsApp connected.")
		wa.paired = true
	case *events.Message:
		chat := v.Info.Chat
		isGroup := chat.Server == types.GroupServer

		if wa.discovery {
			if !isGroup {
				return
			}
			text := extractText(v.Message)
			sender := v.Info.PushName
			if sender == "" {
				sender = v.Info.Sender.User
			}
			fmt.Fprintf(os.Stderr, "[DISCOVERY] Group JID: %s | Sender: %s | Text: %d chars\n", redact.JID(chat.String()), redact.Name(sender), len(text))
			return
		}

		// Skip messages sent by this bot (prevent echo loop)
		if wa.client.Store.ID != nil && v.Info.Sender.ToNonAD().String() == wa.client.Store.ID.ToNonAD().String() {
			return
		}

		text := extractText(v.Message)
		if text == "" {
			return
		}

		sender := v.Info.PushName
		if sender == "" {
			sender = v.Info.Sender.User
		}

		// 1:1 DMs aren't a supported surface — the bot works in groups.
		// Redirect with a bilingual nudge. Sender may be a LID (privacy-
		// preserving identifier) so we hand the full MessageSource to the
		// handler and let it resolve to a phone number for the membership
		// lookup.
		if !isGroup {
			wa.handleDM(context.Background(), chat, v.Info.MessageSource)
			return
		}

		// Group auto-create (Story 2.1): record any group that messages us
		// so the dispatcher can route subsequent turns by onboarding_state.
		if !wa.gateInbound(context.Background(), chat) {
			return
		}

		fmt.Fprintf(os.Stderr, "[MSG] %s in %s: %d chars\n", redact.Name(sender), redact.JID(chat.String()), len(text))
		wa.incoming <- Message{GroupID: chat.String(), Sender: sender, Text: text}

	case *events.GroupInfo:
		// Bot kicked / removed from a group → no-op (D17). The groups row,
		// members, tasks, and conversation history are all preserved so a
		// later re-add resumes seamlessly via Story 2.1's auto-create skip
		// (existing row → no AutoCreate, dispatcher routes by state).
		if wa.client.Store.ID == nil {
			return
		}
		if isBotLeaving(v.Leave, *wa.client.Store.ID) {
			slog.Info("bot removed from group",
				slog.String("group_id", redact.JID(v.JID.String())))
		}
	}
}

// isBotLeaving reports whether the bot's JID appears in the Leave list of a
// GroupInfo event. Pure function for testability — handles ID/AD-suffix
// normalization via ToNonAD so device-suffix variants compare correctly.
func isBotLeaving(leavers []types.JID, botJID types.JID) bool {
	bot := botJID.ToNonAD().String()
	for _, j := range leavers {
		if j.ToNonAD().String() == bot {
			return true
		}
	}
	return false
}

// gateInbound applies allowlist gating + group auto-create, then delivers
// every accepted message to the main loop. The dispatcher (Story 2.2)
// downstream routes by groups.onboarding_state.
//
// Allowlist semantics: when ALLOWED_PHONES is empty the allowlist permits
// every participant — anyone can talk to the bot. When ALLOWED_PHONES
// contains at least one entry, only groups with an allowlisted participant
// are accepted; the rest are dropped silently with no DB writes.
//
// Every accepted group is treated identically: if a groups row exists,
// reuse it; otherwise auto-create with the seed member set. The legacy
// "tenant-zero" group has no runtime special-case — its row exists because
// the migration backfill created it.
func (wa *WhatsApp) gateInbound(ctx context.Context, chat types.JID) bool {
	phones, name, err := wa.groupInfo(ctx, chat)
	if err != nil {
		// Fail closed — without a participant list we can't seed members.
		slog.Info("dropped inbound (group info lookup failed)",
			slog.String("group_id", "<dropped>"),
			slog.String("error", err.Error()),
		)
		return false
	}

	// Open mode (no allowlist configured) — seed with every participant.
	seed := phones
	if wa.allowlist != nil && wa.allowlist.Size() > 0 {
		seed = wa.allowlist.FilterAllowed(phones)
		if len(seed) == 0 {
			slog.Info("dropped inbound (no allowlisted participants)",
				slog.String("group_id", "<dropped>"),
			)
			return false
		}
	}
	// Never seed the bot's own phone as a "member" — otherwise onboarding
	// asks the user to name the bot.
	seed = wa.filterSelf(seed)

	jid := chat.String()

	if wa.groups != nil {
		row, err := wa.groups.Get(ctx, jid)
		if err != nil {
			slog.Error("groups.Get failed", slog.String("group_id", redact.JID(jid)), slog.String("error", err.Error()))
			return false
		}
		if row == nil {
			if err := wa.groups.AutoCreate(ctx, jid, name, seed); err != nil {
				slog.Error("groups.AutoCreate failed", slog.String("group_id", redact.JID(jid)), slog.String("error", err.Error()))
				return false
			}
			slog.Info("auto-created group", slog.String("group_id", redact.JID(jid)), slog.String("name", redact.Name(name)))
			// Privacy disclosure on first contact (bilingual, before language
			// is locked in onboarding). Best-effort — if it fails to send, the
			// group still proceeds; we log and move on rather than refusing
			// to handle their message.
			if err := wa.Write(jid, disclosureMessage); err != nil {
				slog.Error("disclosure send failed", slog.String("group_id", redact.JID(jid)), slog.String("error", err.Error()))
			} else {
				slog.Info("disclosure sent", slog.String("group_id", redact.JID(jid)))
			}
		}
	}

	return true
}

// filterSelf returns phones with the bot's own number removed. The bot
// participates in every group it's added to, but it's a system actor, not
// a user — including it as a member would make onboarding ask a user to
// pick a display_name for the bot itself.
func (wa *WhatsApp) filterSelf(phones []string) []string {
	if wa.client == nil || wa.client.Store == nil || wa.client.Store.ID == nil {
		return phones
	}
	self := wa.client.Store.ID.User
	out := phones[:0:0]
	for _, p := range phones {
		if p != self {
			out = append(out, p)
		}
	}
	return out
}

// disclosureMessage is the bilingual privacy disclosure posted once to each
// group on first contact (right after the groups row is auto-created). It's
// sent before onboarding runs, so the language hasn't been locked yet —
// both English and Hebrew are included in a single message and readers can
// ignore whichever half they don't read.
const disclosureMessage = `Hi! I'm Nudnik — a task-management bot for this group. Quick FYI before we start:

• I read this group's messages to track tasks and send reminders.
• Messages are processed by Google's Gemini API (Google's terms apply).
• Only names, phone numbers, and tasks are stored — on an encrypted server.
• Raw messages aren't saved anywhere.
• To remove me, just kick me out of the group. No hard feelings.

—

שלום! אני נודניק — בוט לניהול משימות לקבוצה הזאת. כמה מילים לפני שמתחילים:

• אני קורא את ההודעות בקבוצה כדי לנהל משימות ולשלוח תזכורות.
• ההודעות מעובדות אצל Gemini של Google (התנאים של Google חלים).
• רק שמות, מספרי טלפון ומשימות נשמרים בשרת מוצפן.
• תוכן ההודעות עצמן לא נשמר בשום מקום.
• רוצים שאצא? פשוט תזרקו אותי מהקבוצה. הכל טוב.`

// dmRedirectNewSender is the bilingual reply sent when someone DMs the bot
// without being a member of any group — the bot's working surface is a
// group chat, not a 1:1.
const dmRedirectNewSender = "Hey, please open a group and invite me there. I work best in a team!\nהיי! אני מעדיף לעבוד בקבוצה. תזמינו אותי לקבוצה ונמשיך שם!"

// dmRedirectKnownSender is the gentler nudge for senders who already belong
// to at least one group — they have a working surface, they just chose the
// wrong one.
const dmRedirectKnownSender = "Hey, let's keep this in our group — more fun there.\nהיי, בוא נמשיך בקבוצה שלנו! כיף לי שם."

// handleDM responds to a 1:1 message. The exact text depends on whether the
// sender is already a known group member (gentle nudge back to the group)
// or someone the bot has never seen (full bilingual invite message).
//
// Modern WhatsApp can identify the sender as a LID (Linked-Device ID — a
// privacy-preserving alias that doesn't look like a phone number) instead
// of the real phone JID. We resolve to a phone number via SenderAlt when
// available, falling back to whatsmeow's LIDStore. Members are stored by
// phone in our DB, so the resolution is required for the lookup to hit.
func (wa *WhatsApp) handleDM(ctx context.Context, chat types.JID, ms types.MessageSource) {
	phone := wa.senderPhoneNumber(ctx, ms)

	msg := dmRedirectNewSender
	known := false
	if wa.members != nil && phone != "" {
		var err error
		known, err = wa.members.HasAnyMember(ctx, phone)
		if err != nil {
			slog.Error("dm: members lookup failed", slog.String("sender", redact.Phone(phone)), slog.String("error", err.Error()))
			return
		}
		if known {
			msg = dmRedirectKnownSender
		}
	}
	if err := wa.Write(chat.String(), msg); err != nil {
		slog.Error("dm: send redirect failed", slog.String("chat", redact.JID(chat.String())), slog.String("error", err.Error()))
		return
	}
	slog.Info("dm: sent redirect", slog.String("sender", redact.Phone(phone)), slog.Bool("known", known))
}

// senderPhoneNumber returns the sender's phone-number `User` (e.g.
// "972546260906"), resolving from LID via SenderAlt or whatsmeow's LIDStore
// when the underlying Sender JID is in LID form. Returns "" if no phone
// could be resolved (in which case the caller falls back to the
// "unknown sender" copy).
func (wa *WhatsApp) senderPhoneNumber(ctx context.Context, ms types.MessageSource) string {
	if ms.Sender.Server == types.DefaultUserServer {
		return ms.Sender.User
	}
	// LID or hosted-LID sender — try the alternative address first.
	if !ms.SenderAlt.IsEmpty() && ms.SenderAlt.Server == types.DefaultUserServer {
		return ms.SenderAlt.User
	}
	// Last resort: ask whatsmeow's LIDStore.
	if wa.client != nil && wa.client.Store != nil && wa.client.Store.LIDs != nil {
		pn, err := wa.client.Store.LIDs.GetPNForLID(ctx, ms.Sender)
		if err != nil {
			slog.Info("dm: LID→PN lookup failed", slog.String("lid", redact.JID(ms.Sender.String())), slog.String("error", err.Error()))
			return ""
		}
		if !pn.IsEmpty() && pn.Server == types.DefaultUserServer {
			return pn.User
		}
	}
	return ""
}

// fetchGroupInfo resolves the participants' international-format phones plus
// the group's display name via whatsmeow's GetGroupInfo. PhoneNumber is
// preferred over JID because newer WhatsApp deployments expose participants
// as LIDs in the JID field — PhoneNumber holds the actual phone.
func (wa *WhatsApp) fetchGroupInfo(ctx context.Context, jid types.JID) ([]string, string, error) {
	info, err := wa.client.GetGroupInfo(ctx, jid)
	if err != nil {
		return nil, "", err
	}
	phones := make([]string, 0, len(info.Participants))
	for _, p := range info.Participants {
		switch {
		case p.PhoneNumber.User != "":
			phones = append(phones, p.PhoneNumber.User)
		case p.JID.Server == types.DefaultUserServer && p.JID.User != "":
			phones = append(phones, p.JID.User)
		}
	}
	return phones, info.Name, nil
}

func extractText(msg *waE2E.Message) string {
	if msg == nil {
		return ""
	}
	if t := msg.GetConversation(); t != "" {
		return t
	}
	if ext := msg.GetExtendedTextMessage(); ext != nil {
		return ext.GetText()
	}
	return ""
}

func (wa *WhatsApp) Read() (Message, error) {
	msg, ok := <-wa.incoming
	if !ok {
		return Message{}, fmt.Errorf("channel closed")
	}
	return msg, nil
}

func (wa *WhatsApp) Write(groupID, text string) error {
	if !wa.paired {
		return fmt.Errorf("not paired yet — scan QR code first")
	}
	jid, err := types.ParseJID(groupID)
	if err != nil {
		return fmt.Errorf("invalid group_id %q: %w", groupID, err)
	}
	wa.humanize(jid)
	_, err = wa.client.SendMessage(context.Background(), jid, &waE2E.Message{
		Conversation: proto.String("🤖 " + text),
	})
	return err
}

// humanize fires the WhatsApp "typing…" presence indicator at the given
// chat and pauses for a small random interval before returning. Used
// inside Write/WriteWithMentions so the bot's replies feel composed
// rather than instant. Best-effort — a presence-send failure is
// silently ignored (the actual SendMessage call still goes out).
//
// WhatsApp's typing indicator times out around 10s, so we refresh the
// presence halfway through the longest possible delay. Cheap insurance
// against the "typing…" UI vanishing before the message arrives.
func (wa *WhatsApp) humanize(chat types.JID) {
	_ = wa.client.SendChatPresence(context.Background(), chat, types.ChatPresenceComposing, types.ChatPresenceMediaText)
	delay := humanizeDelay()
	if delay > 6*time.Second {
		time.Sleep(5 * time.Second)
		_ = wa.client.SendChatPresence(context.Background(), chat, types.ChatPresenceComposing, types.ChatPresenceMediaText)
		time.Sleep(delay - 5*time.Second)
	} else {
		time.Sleep(delay)
	}
}

// humanizeDelay returns a uniform random pause in [2s, 10s).
func humanizeDelay() time.Duration {
	return 2*time.Second + time.Duration(rand.Int64N(8000))*time.Millisecond
}

// RegisterRoutes adds WhatsApp-specific HTTP handlers (health check, pairing
// page) to the provided mux. Call this from main.go instead of having the
// WhatsApp struct start its own HTTP listener.
func (wa *WhatsApp) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if wa.paired {
			fmt.Fprint(w, "paired")
		} else {
			fmt.Fprint(w, "waiting for QR pairing")
		}
	})
	mux.HandleFunc("/pair", func(w http.ResponseWriter, r *http.Request) {
		token := os.Getenv("QR_TOKEN")
		if token != "" && r.URL.Query().Get("token") != token {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		if wa.paired {
			fmt.Fprint(w, "<h1>Already paired!</h1>")
			return
		}
		if wa.pairCode == "" {
			fmt.Fprint(w, `<h1>Generating pairing code...</h1><meta http-equiv='refresh' content='3'>`)
			return
		}
		fmt.Fprintf(w, `<html><body style="display:flex;justify-content:center;align-items:center;height:100vh;margin:0;flex-direction:column;font-family:sans-serif">
<h2>WhatsApp Pairing Code</h2>
<p style="font-size:48px;letter-spacing:8px;font-weight:bold">%s</p>
<p>Open WhatsApp &gt; Linked Devices &gt; Link a Device &gt; Link with phone number</p>
<p>Enter this code. It expires in ~2 minutes.</p>
<meta http-equiv='refresh' content='10'>
</body></html>`, wa.pairCode)
	})
}

// SendDM sends a direct (private) message to an individual phone number.
// phone should be in international format without +, e.g. "972501234567".
// This is NOT part of the IMessenger interface — it's used for OTP delivery.
func (wa *WhatsApp) SendDM(phone, text string) error {
	if !wa.paired {
		return fmt.Errorf("not paired yet")
	}
	jid, err := types.ParseJID(phone + "@s.whatsapp.net")
	if err != nil {
		return fmt.Errorf("invalid phone %q: %w", phone, err)
	}
	_, err = wa.client.SendMessage(context.Background(), jid, &waE2E.Message{
		Conversation: proto.String(text),
	})
	return err
}

func (wa *WhatsApp) WriteWithMentions(groupID, text string, mentions []Mention) error {
	if !wa.paired {
		return fmt.Errorf("not paired yet — scan QR code first")
	}
	if len(mentions) == 0 {
		return wa.Write(groupID, text)
	}
	jid, err := types.ParseJID(groupID)
	if err != nil {
		return fmt.Errorf("invalid group_id %q: %w", groupID, err)
	}

	jids := make([]string, len(mentions))
	for i, m := range mentions {
		jids[i] = m.Phone + "@s.whatsapp.net"
	}

	wa.humanize(jid)
	_, err = wa.client.SendMessage(context.Background(), jid, &waE2E.Message{
		ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: proto.String("🤖 " + text),
			ContextInfo: &waE2E.ContextInfo{
				MentionedJID: jids,
			},
		},
	})
	return err
}
