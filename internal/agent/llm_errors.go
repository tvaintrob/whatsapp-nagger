package agent

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"

	"google.golang.org/genai"

	"github.com/lizozom/whatsapp-nagger/internal/analytics"
	"github.com/lizozom/whatsapp-nagger/internal/db"
)

// jailbreakCalloutsEN / jailbreakCalloutsHE are the bot's reply when
// handle_jailbreak_attempt fires. Deliberately minimal — a flat "no"
// with a sarcastic emoji lands harder than a paragraph. One is picked
// uniformly at random per call.
var jailbreakCalloutsEN = []string{
	"No. 🙄",
	"No. 😏",
	"Nope. 😒",
	"Not happening. 😏",
}

var jailbreakCalloutsHE = []string{
	"לא. 🙄",
	"לא. 😏",
	"ממש לא. 😒",
	"לא קורה. 😏",
}

// jailbreakCalloutMessage returns one randomly-chosen sarcastic line in
// the group's language (falls back to English). Used by the
// handle_jailbreak_attempt tool — the system prompt tells the model to
// repeat the returned line verbatim, so the variation lands as-is.
func jailbreakCalloutMessage(lang string) string {
	pool := jailbreakCalloutsEN
	if lang == "he" {
		pool = jailbreakCalloutsHE
	}
	return pool[rand.IntN(len(pool))]
}

// friendlyLLMError is the user-visible reply we send when the LLM call
// fails (timeout, quota exhausted, transient 5xx, empty candidates,
// etc.). The raw Google error never reaches the user — too noisy and
// often leaks API internals. Bilingual: matches the group's locked
// language, defaults to English.
func friendlyLLMError(lang string) string {
	if lang == "he" {
		return "אופס, לא קלטתי. תנסו שוב בעוד רגע."
	}
	return "Oops, didn't catch that. Try again in a moment."
}

// groupLanguage extracts the language code from a possibly-nil *db.Group.
// Used in error paths where we may not have a full group loaded.
func groupLanguage(g *db.Group) string {
	if g == nil {
		return ""
	}
	return g.Language
}

// recordGeminiFailure emits the gemini_error analytics event with the
// status code (when extractable) and writes a slog.Error with the full
// raw error for operator-side debugging. Keeps the privacy contract:
// the raw error stays in the operator's log surface, never reaches
// the user.
func recordGeminiFailure(ctx context.Context, model string, err error) {
	statusCode := 0
	var apiErr genai.APIError
	if errors.As(err, &apiErr) {
		statusCode = apiErr.Code
	}
	analytics.GeminiError(ctx, model, statusCode)
	slog.Error("gemini api error",
		slog.String("model", model),
		slog.Int("status_code", statusCode),
		slog.String("error", err.Error()),
	)
}
