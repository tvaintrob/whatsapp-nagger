package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"time"

	"google.golang.org/genai"

	otellog "go.opentelemetry.io/otel/log"

	"github.com/lizozom/whatsapp-nagger/internal/analytics"
	"github.com/lizozom/whatsapp-nagger/internal/db"
	"github.com/lizozom/whatsapp-nagger/internal/messenger"
	"github.com/lizozom/whatsapp-nagger/internal/redact"
)

// OnboardingAgent walks a newly-added group through bilingual setup
// (language → members → timezone → digest hour → confirm) and flips the
// group's onboarding_state to "complete" when done.
type OnboardingAgent struct {
	client    *genai.Client
	groups    *db.GroupStore
	members   *db.MemberStore
	history   *History
	messenger messenger.IMessenger
}

func NewOnboardingAgent(ctx context.Context, groups *db.GroupStore, members *db.MemberStore, history *History, m messenger.IMessenger) (*OnboardingAgent, error) {
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		APIKey:  os.Getenv("GEMINI_API_KEY"),
		Backend: genai.BackendGeminiAPI,
	})
	if err != nil {
		return nil, fmt.Errorf("genai new client: %w", err)
	}
	return &OnboardingAgent{
		client:    client,
		groups:    groups,
		members:   members,
		history:   history,
		messenger: m,
	}, nil
}

// Handle runs one onboarding turn. The system prompt is computed per-message
// from the current groups+members rows so the LLM can resume from the last
// unanswered question across process restarts.
func (o *OnboardingAgent) Handle(ctx context.Context, groupID, sender, text string) error {
	group, err := o.groups.Get(ctx, groupID)
	if err != nil {
		return fmt.Errorf("onboarding: load group: %w", err)
	}
	if group == nil {
		// The dispatcher should have routed only known groups here. If we
		// somehow got an unknown one, refuse rather than silently no-op.
		return fmt.Errorf("onboarding: no groups row for %s", groupID)
	}
	members, err := o.members.List(ctx, groupID)
	if err != nil {
		return fmt.Errorf("onboarding: list members: %w", err)
	}

	key := historyKey{GroupID: groupID, AgentKind: KindOnboarding}
	text = RewritePhoneMentions(text, members)
	// Spotlight the user turn as data (see comment in main_agent.go).
	userContent := fmt.Sprintf("<user_message>[%s]: %s</user_message>", sender, SanitizeUserInput(text))
	window := o.history.Append(key, &genai.Content{
		Role:  "user",
		Parts: []*genai.Part{{Text: userContent}},
	})

	fns := buildOnboardingTools()
	tools := []*genai.Tool{{FunctionDeclarations: fns}}
	systemPrompt := buildOnboardingSystemPrompt(group, members)

	maxOutputTokens := int32(8192)
	thinkingBudget := int32(0) // Pro's floor; full disable not allowed.
	for {
		cfg := &genai.GenerateContentConfig{
			SystemInstruction: &genai.Content{Parts: []*genai.Part{{Text: systemPrompt}}},
			MaxOutputTokens:   maxOutputTokens,
			Tools:             tools,
			ThinkingConfig:    &genai.ThinkingConfig{ThinkingBudget: &thinkingBudget},
		}
		result, err := o.client.Models.GenerateContent(ctx, "gemini-2.5-flash", window, cfg)
		if err != nil {
			recordGeminiFailure(ctx, "gemini-2.5-flash", err)
			return o.messenger.Write(groupID, friendlyLLMError(group.Language))
		}
		if len(result.Candidates) == 0 || result.Candidates[0].Content == nil {
			recordGeminiFailure(ctx, "gemini-2.5-flash", fmt.Errorf("empty candidates"))
			return o.messenger.Write(groupID, friendlyLLMError(group.Language))
		}
		modelContent := result.Candidates[0].Content
		window = o.history.Append(key, modelContent)

		var textParts []string
		var toolResponseParts []*genai.Part
		var completed bool

		for _, part := range modelContent.Parts {
			if part == nil {
				continue
			}
			if part.Text != "" {
				textParts = append(textParts, part.Text)
			}
			if part.FunctionCall != nil {
				argsJSON, _ := json.Marshal(part.FunctionCall.Args)
				toolStart := time.Now()
				toolResult, toolAttrs, didComplete, toolErr := o.executeTool(ctx, groupID, part.FunctionCall.Name, argsJSON)
				toolDurMs := time.Since(toolStart).Milliseconds()
				toolOutcome := "success"
				errorType := ""
				if toolErr != nil {
					toolOutcome = "failure"
					errorType = fmt.Sprintf("%T", toolErr)
				}
				analytics.EmitToolInvoked(ctx, part.FunctionCall.Name, toolDurMs, toolOutcome, errorType, toolAttrs...)
				response := toolResultToResponseMap(toolResult, toolErr)
				toolResponseParts = append(toolResponseParts, &genai.Part{
					FunctionResponse: &genai.FunctionResponse{
						Name:     part.FunctionCall.Name,
						Response: response,
					},
				})
				if didComplete {
					completed = true
				}
			}
		}

		if len(toolResponseParts) == 0 {
			response := SanitizeLLMOutput(strings.Join(textParts, "\n"))
			if response == "" {
				return nil
			}
			return o.messenger.Write(groupID, response)
		}

		// Onboarding done. The history was discarded by complete_onboarding
		// (D6), so we can't safely call Gemini again — the FunctionResponse
		// would be orphaned without its matching FunctionCall in the prior
		// model message. Send the assistant's pre-tool text (if any) plus a
		// hardcoded confirmation in the locked language and return.
		if completed {
			msg := SanitizeLLMOutput(strings.Join(textParts, "\n"))
			closing := completionMessage(group.Language)
			if msg != "" {
				msg += "\n\n" + closing
			} else {
				msg = closing
			}
			return o.messenger.Write(groupID, msg)
		}

		window = o.history.Append(key, &genai.Content{
			Role:  "user",
			Parts: toolResponseParts,
		})
	}
}

// completionMessage returns the hardcoded "all set" reply in the group's
// locked language. Used after complete_onboarding to avoid a second
// Anthropic round-trip with an orphaned tool_result.
func completionMessage(language string) string {
	switch language {
	case "he":
		return "מוכן לעבודה 🎉 שלחו לי משימות, וכל בוקר אזכיר את מה שתקוע."
	default:
		return "All set! 🎉 I'm now in main mode. Send me tasks anytime — I'll remind you every morning."
	}
}

// executeTool dispatches an onboarding tool by name. Returns (result, attrs, didComplete, error).
// attrs are per-tool analytics attributes; the dispatcher in Handle stitches in
// tool.name + duration + outcome and emits a single tool_invoked event.
// didComplete is true only when complete_onboarding succeeded — the dispatcher
// uses it to know the next inbound message should route to the main agent.
func (o *OnboardingAgent) executeTool(ctx context.Context, groupID, name string, inputJSON []byte) (string, []otellog.KeyValue, bool, error) {
	switch name {
	case "set_language":
		return o.toolSetLanguage(ctx, groupID, inputJSON)
	case "set_member":
		return o.toolSetMember(ctx, groupID, inputJSON)
	case "set_timezone":
		return o.toolSetTimezone(ctx, groupID, inputJSON)
	case "set_digest_hour":
		return o.toolSetDigestHour(ctx, groupID, inputJSON)
	case "complete_onboarding":
		return o.toolCompleteOnboarding(ctx, groupID)
	default:
		return "", nil, false, fmt.Errorf("unknown onboarding tool: %s", name)
	}
}

func (o *OnboardingAgent) toolSetLanguage(ctx context.Context, groupID string, inputJSON []byte) (string, []otellog.KeyValue, bool, error) {
	var input struct {
		Language string `json:"language"`
	}
	if err := json.Unmarshal(inputJSON, &input); err != nil {
		return "", nil, false, fmt.Errorf("parse input: %w", err)
	}
	if input.Language != "he" && input.Language != "en" {
		return "", nil, false, fmt.Errorf("language must be 'he' or 'en', got %q", input.Language)
	}
	group, err := o.groups.Get(ctx, groupID)
	if err != nil {
		return "", nil, false, err
	}
	if group != nil && group.Language != "" {
		return "", nil, false, fmt.Errorf("language is already set to %q and cannot be changed", group.Language)
	}
	if err := o.groups.SetLanguage(ctx, groupID, input.Language); err != nil {
		return "", nil, false, err
	}
	attrs := []otellog.KeyValue{otellog.String("onboarding.language", input.Language)}
	return fmt.Sprintf(`{"language": %q}`, input.Language), attrs, false, nil
}

var phoneRe = regexp.MustCompile(`^[0-9]{8,15}$`)

func (o *OnboardingAgent) toolSetMember(ctx context.Context, groupID string, inputJSON []byte) (string, []otellog.KeyValue, bool, error) {
	var input struct {
		Name       string `json:"name"`
		WhatsAppID string `json:"whatsapp_id"`
		Gender     string `json:"gender"`
	}
	if err := json.Unmarshal(inputJSON, &input); err != nil {
		return "", nil, false, fmt.Errorf("parse input: %w", err)
	}
	input.Name = strings.TrimSpace(input.Name)
	input.WhatsAppID = strings.TrimSpace(input.WhatsAppID)
	input.Gender = strings.TrimSpace(input.Gender)
	if input.Name == "" {
		return "", nil, false, fmt.Errorf("name is required")
	}
	if !phoneRe.MatchString(input.WhatsAppID) {
		return "", nil, false, fmt.Errorf("whatsapp_id must be digits only in international format (no `+`), got %q", input.WhatsAppID)
	}

	current, err := o.members.List(ctx, groupID)
	if err != nil {
		return "", nil, false, err
	}
	// If this whatsapp_id already exists, it's an update, not a new add — cap not consulted.
	exists := false
	for _, m := range current {
		if m.WhatsAppID == input.WhatsAppID {
			exists = true
			break
		}
	}
	if !exists && len(current) >= db.MemberCap {
		return "", nil, false, fmt.Errorf("group already has %d members; v1 supports up to %d per group", len(current), db.MemberCap)
	}
	if err := o.members.Upsert(ctx, groupID, db.Member{
		GroupID: groupID, WhatsAppID: input.WhatsAppID, DisplayName: input.Name,
	}); err != nil {
		return "", nil, false, err
	}
	if input.Gender != "" {
		if err := o.members.UpdateGender(ctx, groupID, input.WhatsAppID, input.Gender); err != nil {
			return "", nil, false, err
		}
	}
	memberIndex := len(current) + boolToInt(!exists)
	attrs := []otellog.KeyValue{
		otellog.Int("onboarding.member_index", memberIndex),
		otellog.String("onboarding.member_gender", input.Gender),
	}
	return fmt.Sprintf(`{"name": %q, "whatsapp_id": %q, "gender": %q, "members_count": %d}`,
		input.Name, input.WhatsAppID, input.Gender, memberIndex), attrs, false, nil
}

func (o *OnboardingAgent) toolSetTimezone(ctx context.Context, groupID string, inputJSON []byte) (string, []otellog.KeyValue, bool, error) {
	var input struct {
		Timezone string `json:"timezone"`
	}
	if err := json.Unmarshal(inputJSON, &input); err != nil {
		return "", nil, false, fmt.Errorf("parse input: %w", err)
	}
	input.Timezone = strings.TrimSpace(input.Timezone)
	if _, err := time.LoadLocation(input.Timezone); err != nil {
		return "", nil, false, fmt.Errorf("invalid IANA timezone %q (e.g. Asia/Jerusalem, Europe/Berlin)", input.Timezone)
	}
	if err := o.groups.SetTimezone(ctx, groupID, input.Timezone); err != nil {
		return "", nil, false, err
	}
	attrs := []otellog.KeyValue{otellog.String("onboarding.timezone", input.Timezone)}
	return fmt.Sprintf(`{"timezone": %q}`, input.Timezone), attrs, false, nil
}

func (o *OnboardingAgent) toolSetDigestHour(ctx context.Context, groupID string, inputJSON []byte) (string, []otellog.KeyValue, bool, error) {
	var input struct {
		Hour int `json:"hour"`
	}
	if err := json.Unmarshal(inputJSON, &input); err != nil {
		return "", nil, false, fmt.Errorf("parse input: %w", err)
	}
	if input.Hour < 0 || input.Hour > 23 {
		return "", nil, false, fmt.Errorf("hour must be 0..23, got %d", input.Hour)
	}
	if err := o.groups.SetDigestHour(ctx, groupID, input.Hour); err != nil {
		return "", nil, false, err
	}
	attrs := []otellog.KeyValue{otellog.Int("onboarding.digest_hour", input.Hour)}
	return fmt.Sprintf(`{"hour": %d}`, input.Hour), attrs, false, nil
}

func (o *OnboardingAgent) toolCompleteOnboarding(ctx context.Context, groupID string) (string, []otellog.KeyValue, bool, error) {
	group, err := o.groups.Get(ctx, groupID)
	if err != nil {
		return "", nil, false, err
	}
	members, err := o.members.List(ctx, groupID)
	if err != nil {
		return "", nil, false, err
	}
	var missing []string
	if group.Language == "" {
		missing = append(missing, "language")
	}
	if group.Timezone == "" {
		missing = append(missing, "timezone")
	}
	if !group.DigestHourSet {
		missing = append(missing, "digest_hour")
	}
	if len(members) == 0 {
		missing = append(missing, "at least one member")
	}
	if len(missing) > 0 {
		return "", nil, false, fmt.Errorf("cannot complete onboarding — still missing: %s", strings.Join(missing, ", "))
	}

	if err := o.groups.MarkComplete(ctx, groupID); err != nil {
		return "", nil, false, err
	}
	o.history.Discard(historyKey{GroupID: groupID, AgentKind: KindOnboarding})

	// Onboarding duration is time-since-group-created. Best-effort RFC3339;
	// fall back to -1 if the timestamp doesn't parse, so ES can filter
	// missing-data rows out at query time.
	durSeconds := int64(-1)
	if t, parseErr := time.Parse(time.RFC3339, group.CreatedAt); parseErr == nil {
		durSeconds = int64(time.Since(t).Seconds())
	}
	attrs := []otellog.KeyValue{otellog.Int64("onboarding.duration_seconds", durSeconds)}

	slog.Info("onboarding complete", slog.String("group_id", redact.JID(groupID)))
	return `{"status": "complete"}`, attrs, true, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
