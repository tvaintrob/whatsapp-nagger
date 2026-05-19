package analytics

import (
	"strings"
	"time"
)

// MessageLengthBucket buckets an inbound message's character count.
// Boundaries chosen for the "casual chat vs. real content" axis —
// task descriptions tend to be >50 chars, long pastes/forwards >200.
func MessageLengthBucket(text string) string {
	n := len(text)
	switch {
	case n < 10:
		return "tiny"
	case n < 50:
		return "short"
	case n < 200:
		return "medium"
	default:
		return "long"
	}
}

// MessageLangHint is a crude Unicode-range heuristic — no full ML
// language detection needed for the dashboards we want. Counts code
// points in the Hebrew block vs. basic Latin and returns a single
// label per dominant range.
func MessageLangHint(text string) string {
	var hebrew, latin int
	for _, r := range text {
		switch {
		case r >= 0x0590 && r <= 0x05FF:
			hebrew++
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			latin++
		}
	}
	switch {
	case hebrew == 0 && latin == 0:
		return "other"
	case hebrew > 0 && latin > 0 && latin*5 > hebrew && hebrew*5 > latin:
		return "mixed"
	case hebrew > latin:
		return "he"
	case latin > hebrew:
		return "en"
	default:
		return "other"
	}
}

// DueRelativeBucket maps a due-date string ("" or "YYYY-MM-DD") and
// the current time into a coarse relative label. No exact dates leak
// into the event, which would otherwise let a viewer of the events
// reconstruct a person's calendar.
func DueRelativeBucket(due string, now time.Time) string {
	if due == "" {
		return "none"
	}
	t, err := time.Parse("2006-01-02", due)
	if err != nil {
		return "none"
	}
	delta := t.Sub(now.Truncate(24 * time.Hour))
	switch {
	case delta < 0:
		return "past"
	case delta < 24*time.Hour:
		return "today"
	case delta < 7*24*time.Hour:
		return "this_week"
	default:
		return "future"
	}
}

// TaskAgeDaysBucket buckets the age of a task (createdAt to now).
// For task_completed: how long the task lived before getting done.
// For task_deleted: how stale it was when it got removed.
func TaskAgeDaysBucket(createdAt time.Time, now time.Time) string {
	age := now.Sub(createdAt)
	switch {
	case age < 24*time.Hour:
		return "same_day"
	case age < 7*24*time.Hour:
		return "<1w"
	case age < 4*7*24*time.Hour:
		return "1-4w"
	default:
		return "older"
	}
}

// ParticipantCountBucket buckets group size at first contact.
func ParticipantCountBucket(n int) string {
	switch {
	case n <= 2:
		return "2"
	case n <= 5:
		return "3-5"
	default:
		return "6+"
	}
}

// TimezoneCategory maps an IANA timezone (e.g. "Asia/Jerusalem") to
// its first segment as a coarse geographic bucket.
func TimezoneCategory(tz string) string {
	if i := strings.IndexByte(tz, '/'); i > 0 {
		return strings.ToLower(tz[:i])
	}
	return "other"
}

// DigestHourBucket buckets the user-chosen digest hour (0-23) into
// roughly when-they-want-to-see-things-in-the-morning categories.
func DigestHourBucket(h int) string {
	switch {
	case h >= 6 && h <= 9:
		return "morning_6-9"
	case h >= 10 && h <= 13:
		return "midday_10-13"
	case h >= 14 && h <= 17:
		return "afternoon_14-17"
	case h >= 18 && h <= 21:
		return "evening_18-21"
	default:
		return "night_22-5"
	}
}

// OnboardingDurationBucket buckets time-from-group-creation to
// onboarding-completion.
func OnboardingDurationBucket(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "<1m"
	case d < 5*time.Minute:
		return "1-5m"
	case d < 30*time.Minute:
		return "5-30m"
	default:
		return ">30m"
	}
}

// TaskCountBucket buckets a digest's task-count.
func TaskCountBucket(n int) string {
	switch {
	case n <= 3:
		return "1-3"
	case n <= 10:
		return "4-10"
	default:
		return "11+"
	}
}

// OverdueCountBucket buckets the count that tripped a nag-DM threshold.
func OverdueCountBucket(n int) string {
	switch {
	case n <= 10:
		return "4-10"
	case n <= 20:
		return "11-20"
	default:
		return "21+"
	}
}
