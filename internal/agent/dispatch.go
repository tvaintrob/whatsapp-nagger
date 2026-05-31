package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"time"

	"github.com/lizozom/whatsapp-nagger/internal/analytics"
	"github.com/lizozom/whatsapp-nagger/internal/db"
	"github.com/lizozom/whatsapp-nagger/internal/messenger"
	"github.com/lizozom/whatsapp-nagger/internal/redact"
)

// Dispatcher routes inbound messages to either the main agent or the
// onboarding agent based on groups.onboarding_state (architecture D1).
// It also bumps groups.last_active_at after each successful handle (D18).
//
// One Dispatcher instance is owned by main.go; both schedulers and the
// inbound message loop call into it.
type Dispatcher struct {
	groups     *db.GroupStore
	members    *db.MemberStore
	counts     *turnCountsCache // 30s TTL'd (participant, pending-task) counts for analytics
	main       *Agent
	onboarding *OnboardingAgent
	messenger  messenger.IMessenger
}

func NewDispatcher(groups *db.GroupStore, members *db.MemberStore, tasks *db.TaskStore, main *Agent, onboarding *OnboardingAgent, m messenger.IMessenger) *Dispatcher {
	return &Dispatcher{
		groups:     groups,
		members:    members,
		counts:     newTurnCountsCache(tasks, 30*time.Second),
		main:       main,
		onboarding: onboarding,
		messenger:  m,
	}
}

// newTurnID returns a hex token for correlating events emitted during
// one inbound message. Short, opaque, no PII. 16 hex chars = 64 bits
// of entropy — more than enough to avoid collisions at this scale.
func newTurnID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// buildTurnContext fetches the per-group attributes that ride along
// with every analytics event for this turn. Failures here are
// non-fatal — the event still fires with whatever fields were
// resolvable; nothing crashes the message-handling path.
//
// The (participant, pending-task) counts are sourced from a 30s TTL
// cache to bound DB load under bursty per-group activity. The group
// row read isn't cached separately because the dispatcher needs the
// row for its routing decision anyway — same query either way.
func (d *Dispatcher) buildTurnContext(ctx context.Context, groupID, sender, agentKind string, group *db.Group, lockWaitMs int64) analytics.TurnContext {
	tc := analytics.TurnContext{
		TurnID:      newTurnID(),
		AgentKind:   agentKind,
		GroupIDHash: redact.JID(groupID),
		ActorIDHash: redact.Phone(sender),
		LockWaitMs:  lockWaitMs,
	}
	if group != nil {
		tc.GroupLang = group.Language
		tc.GroupFinancial = group.FinancialEnabled
	}
	counts := d.counts.fetch(groupID)
	tc.ParticipantCount = counts.Participants
	tc.TasksPendingCount = counts.TasksPending
	return tc
}

// Handle processes one inbound message. Loads the group row, routes to the
// appropriate agent, and updates last_active_at. The agents themselves own
// the response delivery — onboarding is silent today (stub) and the main
// agent's response is sent here after HandleMessage returns. lockWaitMs is
// the time the caller spent waiting on the per-group mutex before invoking
// Handle; it rides on every analytics event in the turn via TurnContext.
func (d *Dispatcher) Handle(ctx context.Context, groupID, sender, text string, lockWaitMs int64) error {
	group, err := d.groups.Get(ctx, groupID)
	if err != nil {
		return fmt.Errorf("dispatcher: load group %s: %w", groupID, err)
	}

	// Decide which agent handles this turn before building the analytics
	// context (we want agent.kind populated correctly on every event).
	agentKind := "main"
	if group != nil && group.OnboardingState != "complete" {
		agentKind = "onboarding"
	}
	tc := d.buildTurnContext(ctx, groupID, sender, agentKind, group, lockWaitMs)
	ctx = analytics.WithTurnContext(ctx, tc)

	// Top-of-funnel event — fires for every inbound user turn. Downstream
	// events share the same turn.id so Kibana funnels join cleanly.
	analytics.MessageReceived(ctx,
		analytics.MessageLengthBucket(text),
		analytics.MessageLangHint(text),
		false, // is_dm: dispatcher only sees group turns; DM redirect path emits its own event
		"success",
	)

	if group == nil {
		// Tenant zero may not have a row in dev (no migration run); fall through
		// to the main agent rather than dropping. In prod the migration backfill
		// guarantees a row exists for tenant zero, and the messenger's auto-create
		// guarantees one for any allowlisted friend group.
		slog.Info("dispatcher: no group row, defaulting to main",
			slog.String("group_id", redact.JID(groupID)))
		analytics.DispatcherRouted(ctx, "main", "no_group_row")
		return d.handleMain(ctx, groupID, sender, text)
	}

	if group.OnboardingState == "complete" {
		analytics.DispatcherRouted(ctx, "main", "completed")
		if err := d.handleMain(ctx, groupID, sender, text); err != nil {
			return err
		}
	} else {
		analytics.DispatcherRouted(ctx, "onboarding", "onboarding_state")
		if err := d.onboarding.Handle(ctx, groupID, sender, text); err != nil {
			return fmt.Errorf("dispatcher: onboarding handle: %w", err)
		}
	}

	if err := d.groups.UpdateLastActive(ctx, groupID); err != nil {
		// Last-active is observability — log and swallow rather than failing
		// the message handle.
		slog.Error("dispatcher: update last_active_at",
			slog.String("group_id", redact.JID(groupID)), slog.String("error", err.Error()))
	}
	return nil
}

func (d *Dispatcher) handleMain(ctx context.Context, groupID, sender, text string) error {
	response, err := d.main.HandleMessage(ctx, groupID, sender, text)
	if err != nil {
		return fmt.Errorf("dispatcher: main handle: %w", err)
	}
	if response == "" {
		return nil
	}
	var members []db.Member
	if d.members != nil {
		members, _ = d.members.List(ctx, groupID)
	}
	resolved, mentions := ResolveMentions(response, members)
	var sendErr error
	if len(mentions) > 0 {
		sendErr = d.messenger.WriteWithMentions(groupID, resolved, mentions)
	} else {
		sendErr = d.messenger.Write(groupID, response)
	}
	if sendErr != nil {
		analytics.MessengerSendFailed(ctx, fmt.Sprintf("%T", sendErr))
	}
	return sendErr
}
