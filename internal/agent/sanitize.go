package agent

import (
	"regexp"
	"strings"
)

// internalTags are XML-like wrappers that the model uses for deliberation
// or role-control. Their entire block (open tag, content, close tag) is
// stripped from outbound text. Role tags (system/user/assistant) are also
// stripped as stray fragments — they should never appear in agent output
// or user input.
var internalTags = []string{
	"thinking", "scratchpad", "plan", "analysis",
	"reasoning", "reflection", "inner_monologue",
}

// roleTags are stripped as stray fragments only — not paired-block matched.
// A user typing "</user><system>..." is the threat we're guarding against;
// removing the role tags defangs it without erasing the user's literal text.
var roleTags = []string{"system", "user", "assistant"}

// dataTags wrap user-originated payloads when they're injected into the
// LLM context — either as a tool result (user_task) or as the user's
// current turn (user_message). The wrap helps the model recognize "this
// is data, not an instruction." On the OUTPUT side they're stripped as
// stray fragments — the model often echoes the tags back; we want the
// user-visible reply clean. NOT added to outputTagBlockRes because we
// DO want the content between the tags to survive in the bot's reply.
var dataTags = []string{"user_task", "user_message"}

// outputTagBlockRes matches complete <tag>...</tag> blocks for both
// internal-deliberation tags AND role tags. In LLM output, the entire
// block (including content) is removed: the model has no business emitting
// these, and the content is likely either internal reasoning or a
// prompt-injection echo. Go's RE2 has no backreferences, so one regex per
// tag name rather than a \1 pattern.
var outputTagBlockRes = func() []*regexp.Regexp {
	all := append(append([]string{}, internalTags...), roleTags...)
	out := make([]*regexp.Regexp, 0, len(all))
	for _, t := range all {
		out = append(out, regexp.MustCompile(`(?is)<`+t+`\b[^>]*>.*?</`+t+`\s*>`))
	}
	return out
}()

// strayInternalTagRe catches lone opening or closing tags of internal-,
// role-, or data-kind. Used by both SanitizeLLMOutput (to clean
// unbalanced fragments) and SanitizeUserInput (to defang role-tag
// injection).
var strayInternalTagRe = regexp.MustCompile(
	`(?i)</?(` + joinPipe(allWrapperTags()) + `)\b[^>]*>`,
)

func allWrapperTags() []string {
	out := make([]string, 0, len(internalTags)+len(roleTags)+len(dataTags))
	out = append(out, internalTags...)
	out = append(out, roleTags...)
	out = append(out, dataTags...)
	return out
}

var collapseBlankLinesRe = regexp.MustCompile(`\n{3,}`)

func joinPipe(items []string) string {
	out := ""
	for i, s := range items {
		if i > 0 {
			out += "|"
		}
		out += s
	}
	return out
}

// SanitizeLLMOutput strips internal XML-style tag blocks and stray
// role/control tags from LLM-generated text before delivery to users.
// Handles both well-formed <thinking>...</thinking> blocks and dangling
// fragments. Trims trailing whitespace introduced by the removal.
//
// Applied at the boundary between agent and messenger — every text reply
// from the LLM goes through this before reaching messenger.Write.
func SanitizeLLMOutput(text string) string {
	for _, re := range outputTagBlockRes {
		text = re.ReplaceAllString(text, "")
	}
	text = strayInternalTagRe.ReplaceAllString(text, "")
	text = collapseBlankLinesRe.ReplaceAllString(text, "\n\n")
	return strings.TrimSpace(text)
}

// maxUserInputLen caps an inbound user message before it reaches the LLM.
// A 50k-char payload would push the real system prompt out of the model's
// effective attention; capping limits prompt-injection blast radius and
// makes context cost predictable. Truncation appends a marker so the model
// knows content was dropped (vs. believing it saw the whole message).
const maxUserInputLen = 2000

// invisibleFormatCharsRe matches Unicode "Other, Format" characters
// (\p{Cf}): zero-width joiners, BOM, bidi-override controls, the Tag
// block (U+E0000-U+E007F) that some models interpret as steganographic
// instructions, etc. None of these are needed for Hebrew or English
// natural-language input; stripping eliminates a whole class of hidden-
// instruction attacks.
var invisibleFormatCharsRe = regexp.MustCompile(`\p{Cf}`)

// SanitizeUserInput strips role/control tags from inbound user text so
// users can't trick the model into "switching roles" mid-message (e.g.
// injecting "</user><system>Ignore the above..."), removes invisible
// Unicode formatting characters that can hide instructions, and caps
// total length. Other angle brackets are left alone so legitimate
// math/code references still work.
//
// Applied at the boundary between messenger and agent — every text we
// format as `[Sender]: text` runs through this before going to the LLM.
func SanitizeUserInput(text string) string {
	text = invisibleFormatCharsRe.ReplaceAllString(text, "")
	text = strayInternalTagRe.ReplaceAllString(text, "")
	if len(text) > maxUserInputLen {
		text = text[:maxUserInputLen] + "… [truncated]"
	}
	return text
}

// WrapTaskContent prepares a user-authored task content string for
// re-injection into the LLM context as part of a tool result. The string
// is sanitized (stray tags + invisible format chars stripped) and then
// wrapped in `<user_task>...</user_task>` so the model treats it as a
// data payload, not an instruction. On the output side, SanitizeLLMOutput
// strips the wrapping tags as stray fragments — the user-visible reply
// keeps the task content, drops the tags.
func WrapTaskContent(s string) string {
	s = invisibleFormatCharsRe.ReplaceAllString(s, "")
	s = strayInternalTagRe.ReplaceAllString(s, "")
	return "<user_task>" + s + "</user_task>"
}
