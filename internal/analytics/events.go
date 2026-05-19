package analytics

import (
	"context"

	otellog "go.opentelemetry.io/otel/log"
)

// Typed event functions — one per kind of event. Callers MUST attach
// a TurnContext to ctx (via WithTurnContext) BEFORE invoking these;
// the universal attributes (group.id, actor.id, turn.id, counts, etc.)
// come from that context.
//
// Per-event attributes are passed as typed args, NOT free-form maps.
// This is deliberate: every new attribute is a code change, visible
// in review. There is no Track(event, props map[string]any) escape
// hatch, and there shouldn't be — it's how user content sneaks in.
//
// Tool calls are the one exception: every tool call emits a single
// "tool_invoked" event with sparse per-tool attributes (task.content
// for add_task, member.gender for update_member, etc.). The per-tool
// attribute slices are still built from typed otellog.KeyValue calls
// at each tool's branch in the dispatch site — no map-of-anything
// escape hatch — so code review still catches every new attribute.

// MessageReceived fires once per inbound user message that reaches the
// dispatcher — the top of every funnel. Conversion rate from message
// to task = count of tool_invoked events with tool.name=add_task
// sharing the same turn.id.
func MessageReceived(ctx context.Context, lengthBucket, langHint string, isDM bool, outcome string) {
	emit(ctx, "message_received", outcome,
		otellog.String("message.length_bucket", lengthBucket),
		otellog.String("message.lang_hint", langHint),
		otellog.Bool("message.is_dm", isDM),
	)
}

// EmitToolInvoked is the single channel for every tool call across
// both main and onboarding agents. Each tool's dispatch site builds
// a typed []otellog.KeyValue slice with per-tool attributes (e.g.
// add_task includes task.content + task.due_date; list_tasks
// includes tasks.result_count); this function adds tool.name and
// tool.duration_ms, plus tool.error_type when outcome=="failure",
// then emits one event_action="tool_invoked" record.
//
// outcome is "success" or "failure". errorType is the Go %T type
// of the error when it failed, empty otherwise.
func EmitToolInvoked(ctx context.Context, toolName string, durationMs int64, outcome, errorType string, attrs ...otellog.KeyValue) {
	full := make([]otellog.KeyValue, 0, len(attrs)+3)
	full = append(full,
		otellog.String("tool.name", toolName),
		otellog.Int64("tool.duration_ms", durationMs),
	)
	if errorType != "" {
		full = append(full, otellog.String("tool.error_type", errorType))
	}
	full = append(full, attrs...)
	emit(ctx, "tool_invoked", outcome, full...)
}

// --- Onboarding milestones (not tool calls — group-lifecycle events) ---

func GroupAutoCreated(ctx context.Context, participantCountBucket string) {
	emit(ctx, "group_auto_created", "success",
		otellog.String("participant_count_bucket", participantCountBucket),
	)
}

func DisclosureSent(ctx context.Context, outcome string) {
	emit(ctx, "disclosure_sent", outcome)
}

// --- Schedulers ---

func DigestSent(ctx context.Context, taskCountBucket string) {
	emit(ctx, "digest_sent", "success",
		otellog.String("task_count_bucket", taskCountBucket),
	)
}

func DigestSkippedEmpty(ctx context.Context) {
	emit(ctx, "digest_skipped_empty", "success")
}

func NagDMSent(ctx context.Context, overdueCountBucket string) {
	emit(ctx, "nag_dm_sent", "success",
		otellog.String("overdue_count_bucket", overdueCountBucket),
	)
}

// --- Edge / errors ---

func DMRedirectSent(ctx context.Context, senderKnown bool) {
	emit(ctx, "dm_redirect_sent", "success",
		otellog.Bool("sender_known", senderKnown),
	)
}

func BotRemovedFromGroup(ctx context.Context) {
	emit(ctx, "bot_removed_from_group", "success")
}

func GeminiError(ctx context.Context, model string, statusCode int) {
	emit(ctx, "gemini_error", "failure",
		otellog.String("model", model),
		otellog.Int("status_code", statusCode),
	)
}

// --- Per-turn + infra observability ---

// TurnCompleted closes the bottom of every funnel — one event per
// inbound turn that finished (success or graceful error). All numeric
// fields are raw; ES handles aggregation/bucketing at query time.
// outcome categorizes what the turn produced: "text_only",
// "tool_then_text", "tool_call_only" (rare — model returns only a
// function call and we exit after delivering the tool result),
// "empty" (model replied nothing), or "error" (Gemini failed and we
// returned the friendly fallback).
func TurnCompleted(ctx context.Context, durationMs int64, promptTokens, candidateTokens, toolCalls int, replyChars int, historyDepth int, outcome string) {
	emit(ctx, "turn_completed", outcome,
		otellog.Int64("turn.duration_ms", durationMs),
		otellog.Int("turn.prompt_tokens", promptTokens),
		otellog.Int("turn.candidate_tokens", candidateTokens),
		otellog.Int("turn.tool_calls", toolCalls),
		otellog.Int("turn.reply_chars", replyChars),
		otellog.Int("turn.history_depth", historyDepth),
	)
}

// MessengerSendFailed fires when an outbound WhatsApp/terminal write
// returns an error. Previously these only went to slog — now they're
// in the funnel so we can alert on send-rate regressions.
func MessengerSendFailed(ctx context.Context, errorType string) {
	emit(ctx, "messenger_send_failed", "failure",
		otellog.String("error.type", errorType),
	)
}

// DispatcherRouted records which agent handled an inbound turn and
// why. Useful for "the bot is acting weird in group X" — answers
// "which agent saw this turn?" without leaking the message text.
// reason: "onboarding_state" (group.onboarding_state != complete),
// "completed" (onboarding done), or "no_group_row" (dev/edge case).
func DispatcherRouted(ctx context.Context, agentKind, reason string) {
	emit(ctx, "dispatcher_routed", "success",
		otellog.String("dispatcher.agent_kind", agentKind),
		otellog.String("dispatcher.reason", reason),
	)
}

// GroupLockWait fires when a goroutine had to wait on the per-group
// mutex before handling its message. A consistent climb here means a
// single group is hot enough that messages are queuing behind one
// another — useful capacity signal at >>1000 groups.
func GroupLockWait(ctx context.Context, waitMs int64) {
	emit(ctx, "group_lock_wait", "success",
		otellog.Int64("lock.wait_ms", waitMs),
	)
}

// joinCSV produces a stable comma-separated rendering of a string
// slice. Used only for low-cardinality enum lists like task field names.
func joinCSV(xs []string) string {
	out := ""
	for i, s := range xs {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}
