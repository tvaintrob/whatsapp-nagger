package redact

import "testing"

func TestPhone(t *testing.T) {
	if Phone("") != "<empty>" {
		t.Error("empty should return <empty>")
	}
	a := Phone("972546260906")
	b := Phone("972546260906")
	if a != b {
		t.Errorf("same input should produce same hash: %s vs %s", a, b)
	}
	if a == "972546260906" {
		t.Error("phone should not appear verbatim in redaction")
	}
	if len(a) != len("ph:")+8 {
		t.Errorf("expected fixed-length ph: prefix + 8 hex, got %q", a)
	}
	if Phone("972546260906") == Phone("972547084477") {
		t.Error("different phones should hash differently")
	}
}

func TestJID(t *testing.T) {
	if JID("") != "<empty>" {
		t.Error("empty should return <empty>")
	}
	a := JID("120363407962329396@g.us")
	if a == "120363407962329396@g.us" {
		t.Error("JID should not appear verbatim in redaction")
	}
	if !startsWith(a, "g:") {
		t.Errorf("expected g: prefix, got %q", a)
	}
	// Distinguishable from phone redaction
	if JID("972546260906") == Phone("972546260906") {
		t.Error("JID and Phone of same input should differ (different namespaces)")
	}
}

func TestName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "<empty>"},
		{"Liza", "Liza"},
		{"Liza Katz", "Liza"},
		{"Maria del Carmen", "Maria"},
		{"OneWord", "OneWord"},
		{"Tab\tSeparated", "Tab"},
	}
	for _, c := range cases {
		if got := Name(c.in); got != c.want {
			t.Errorf("Name(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func startsWith(s, prefix string) bool {
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}
