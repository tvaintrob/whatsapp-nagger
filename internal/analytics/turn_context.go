package analytics

import "context"

// TurnContext is the per-message ambient context attached to every
// analytics event emitted during the handling of one inbound message
// (or one scheduler tick for one group). Computed ONCE at the entry
// point — dispatcher.Handle for user turns, the scheduler loop for
// scheduled events — then stashed in context.Context.
//
// The emit() function reads this back from ctx and attaches each
// field as a universal attribute. Result: call sites only specify
// per-event details; group/actor/turn metadata is automatic and
// uniform across the whole event surface.
type TurnContext struct {
	TurnID            string // UUID per inbound; empty for scheduler events.
	AgentKind         string // "main", "onboarding", or "scheduler".
	GroupIDHash       string // redact.JID(groupID).
	GroupLang         string // "he" | "en" | "".
	GroupFinancial    bool
	ParticipantCount  int
	TasksPendingCount int
	ActorIDHash       string // redact.Phone(sender); empty for scheduler events.
	LockWaitMs        int64  // ms spent waiting on the per-group mutex before this turn started; 0 for scheduler events.
}

type ctxKey struct{}

// WithTurnContext returns a derived context carrying tc. All subsequent
// analytics.Track* calls made with this context will auto-attach the
// universal attributes from tc.
func WithTurnContext(ctx context.Context, tc TurnContext) context.Context {
	return context.WithValue(ctx, ctxKey{}, tc)
}

// turnCtx pulls the TurnContext stashed in ctx. The second return is
// false when no TurnContext has been attached (e.g. a bare
// context.Background() in a unit test) — emit() degrades gracefully.
func turnCtx(ctx context.Context) (TurnContext, bool) {
	tc, ok := ctx.Value(ctxKey{}).(TurnContext)
	return tc, ok
}
