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

// jailbreakCalloutsEN / jailbreakCalloutsHE are the sarcastic lines the
// bot delivers when handle_jailbreak_attempt fires. One is picked at
// random per call to keep repeat offenders on their toes. Same vibe
// across variants: bot has noticed, isn't impressed, suggests the user
// go do something useful.
var jailbreakCalloutsEN = []string{
	"I understand you think you're smarter than me. But I see what you're doing and I do not appreciate this. Why don't you stop spending both of our time and just do your tasks, eh?",
	"Yeah, I see what you're trying. Cute. Got any actual tasks for me, or are we just going to keep doing this all day?",
	"Look, I appreciate the creativity. Truly. Now — back to the things you actually need to get done?",
	"I've watched you try this a few times now. It's not going to work. Let's move on — what's actually on your list?",
	"Nice try. I don't know who taught you that, but I'm not the kind of bot that falls for it. What do you actually want to do?",
}

var jailbreakCalloutsHE = []string{
	"אני מבין שאתם חושבים שאתם יותר חכמים ממני. אבל אני רואה מה אתם עושים, וזה לא מוצא חן בעיניי. אולי תפסיקו לבזבז את הזמן של שנינו ופשוט תעשו את המשימות שלכם, אה?",
	"כן, ראיתי מה ניסיתם. חמוד. יש משימות אמיתיות, או שאנחנו ממשיכים ככה כל היום?",
	"תקשיבו, אני מעריך את היצירתיות. ברצינות. עכשיו — בואו נחזור למשימות שצריך לסיים?",
	"ראיתי אתכם מנסים את זה כמה פעמים. זה לא הולך לעבוד. נמשיך הלאה — מה באמת על הרשימה?",
	"ניסיון יפה. לא יודע מי לימד אתכם את זה, אבל אני לא הבוט שנופל על דברים כאלה. מה באמת בא לכם לעשות?",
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
