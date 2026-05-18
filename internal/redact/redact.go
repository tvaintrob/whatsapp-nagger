// Package redact provides one-way short hashes for PII in log lines.
//
// Logs go to Fly's log aggregator and anyone with `fly logs` access can read
// them. Phones and group JIDs are stable identifiers, so we replace them
// with short SHA-256 prefixes — still useful for correlating related events
// in a single line ("this hash got messaged then got a reply") without
// exposing the underlying personal data.
package redact

import (
	"crypto/sha256"
	"encoding/hex"
)

// Phone returns a short opaque hash for a phone number or other stable
// identifier. Empty input returns the literal string "<empty>" so a log
// line never has a bare blank value next to its key.
func Phone(p string) string {
	if p == "" {
		return "<empty>"
	}
	sum := sha256.Sum256([]byte(p))
	return "ph:" + hex.EncodeToString(sum[:4]) // 8 hex chars = 32 bits, plenty for log correlation
}

// JID returns a short opaque hash for a WhatsApp group/user JID (or any
// other identifier you don't want appearing in logs verbatim). Distinguished
// from Phone() by prefix only — different namespace, same one-way semantics.
func JID(j string) string {
	if j == "" {
		return "<empty>"
	}
	sum := sha256.Sum256([]byte(j))
	return "g:" + hex.EncodeToString(sum[:4])
}

// Name returns a redaction of a display name suitable for logs. Currently
// returns only the first whitespace-separated token (so "Liza Katz" → "Liza")
// — first names tend to be much less identifying than full names, and they
// still let humans recognize their own activity in support traces.
func Name(n string) string {
	if n == "" {
		return "<empty>"
	}
	for i, r := range n {
		if r == ' ' || r == '\t' {
			return n[:i]
		}
	}
	return n
}
