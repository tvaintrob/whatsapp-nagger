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
// All bucket helpers live in bucket.go so the bucket boundaries are
// reviewable in one place.

// MessageReceived fires once per inbound user message that reaches the
// dispatcher — the top of every funnel. Conversion rate from message
// to task = count of task_added events sharing the same turn.id.
func MessageReceived(ctx context.Context, lengthBucket, langHint string, isDM bool, outcome string) {
	emit(ctx, "message_received", outcome,
		otellog.String("message.length_bucket", lengthBucket),
		otellog.String("message.lang_hint", langHint),
		otellog.Bool("message.is_dm", isDM),
	)
}

// --- Task lifecycle ---

func TaskAdded(ctx context.Context, hasAssignee bool, dueRelative, content, dueDate string) {
	emit(ctx, "task_added", "success",
		otellog.Bool("task.has_assignee", hasAssignee),
		otellog.String("task.due_relative", dueRelative),
		otellog.String("task.content", content),
		otellog.String("task.due_date", dueDate),
	)
}

func TaskCompleted(ctx context.Context, ageDaysBucket string, wasOverdue bool) {
	emit(ctx, "task_completed", "success",
		otellog.String("task.age_days_bucket", ageDaysBucket),
		otellog.Bool("task.was_overdue", wasOverdue),
	)
}

func TaskDeleted(ctx context.Context, ageDaysBucket string, wasCompleted bool) {
	emit(ctx, "task_deleted", "success",
		otellog.String("task.age_days_bucket", ageDaysBucket),
		otellog.Bool("task.was_completed", wasCompleted),
	)
}

func TaskUpdated(ctx context.Context, fieldsChanged []string, content, dueDate string) {
	// Render as a comma-separated string for Elastic friendliness — array
	// indexing of low-cardinality enums is fine and queryable.
	emit(ctx, "task_updated", "success",
		otellog.String("task.fields_changed", joinCSV(fieldsChanged)),
		otellog.String("task.content", content),
		otellog.String("task.due_date", dueDate),
	)
}

// TasksListed fires every time the agent calls list_tasks. statusFilter
// is the raw filter string ("pending"/"done"/""); hasAssigneeFilter
// captures whether the LLM narrowed by assignee. Result count is bucketed
// to avoid leaking sensitive head-counts in low-volume groups.
func TasksListed(ctx context.Context, hasAssigneeFilter bool, statusFilter, resultCountBucket string) {
	emit(ctx, "tasks_listed", "success",
		otellog.Bool("tasks.has_assignee_filter", hasAssigneeFilter),
		otellog.String("tasks.status_filter", statusFilter),
		otellog.String("tasks.result_count_bucket", resultCountBucket),
	)
}

// --- Members ---

// MemberUpdated fires on update_member. Gender is low-cardinality (m/f
// and rare nulls) so we log it; display_name is high-cardinality PII and
// stays out of telemetry — we only record whether it changed via the
// fields_changed list.
func MemberUpdated(ctx context.Context, fieldsChanged []string, gender string) {
	emit(ctx, "member_updated", "success",
		otellog.String("member.fields_changed", joinCSV(fieldsChanged)),
		otellog.String("member.gender", gender),
	)
}

// --- Jailbreak ---

// LanguageChanged fires when the user switches the group's language
// post-onboarding via set_language. Distinct from
// onboarding_language_set so the funnel can separate initial setup
// from explicit relanguage events.
func LanguageChanged(ctx context.Context, fromLang, toLang string) {
	emit(ctx, "language_changed", "success",
		otellog.String("from_lang", fromLang),
		otellog.String("to_lang", toLang),
	)
}

// JailbreakCallout fires when the agent calls handle_jailbreak_attempt.
// Capped to once per conversation by prompt instruction, so each emission
// represents one user who pushed past the 2-3 attempt threshold.
func JailbreakCallout(ctx context.Context, lang string) {
	emit(ctx, "jailbreak_callout", "success",
		otellog.String("lang", lang),
	)
}

// --- Onboarding funnel ---

func GroupAutoCreated(ctx context.Context, participantCountBucket string) {
	emit(ctx, "group_auto_created", "success",
		otellog.String("participant_count_bucket", participantCountBucket),
	)
}

func DisclosureSent(ctx context.Context, outcome string) {
	emit(ctx, "disclosure_sent", outcome)
}

func OnboardingLanguageSet(ctx context.Context) {
	emit(ctx, "onboarding_language_set", "success")
}

func OnboardingMemberAdded(ctx context.Context, memberIndex int) {
	emit(ctx, "onboarding_member_added", "success",
		otellog.Int("member_index", memberIndex),
	)
}

func OnboardingTimezoneSet(ctx context.Context, timezoneCategory string) {
	emit(ctx, "onboarding_timezone_set", "success",
		otellog.String("timezone_category", timezoneCategory),
	)
}

func OnboardingDigestHourSet(ctx context.Context, hourBucket string) {
	emit(ctx, "onboarding_digest_hour_set", "success",
		otellog.String("hour_bucket", hourBucket),
	)
}

func OnboardingCompleted(ctx context.Context, durationBucket string) {
	emit(ctx, "onboarding_completed", "success",
		otellog.String("duration_seconds_bucket", durationBucket),
	)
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

func ToolError(ctx context.Context, toolName, errorType string) {
	emit(ctx, "tool_error", "failure",
		otellog.String("tool.name", toolName),
		otellog.String("error.type", errorType),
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
