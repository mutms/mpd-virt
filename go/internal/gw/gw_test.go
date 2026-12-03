package gw

import (
	"strings"
	"testing"
)

// The wg0 public key is the one VM-controlled string handed to gw —
// only exactly a key may pass.
func TestCheckKey(t *testing.T) {
	if err := CheckKey("6NB6/mPLDnwJZIrYASFuEgJWmDqEzQZkbwqiR2JbYUM="); err != nil {
		t.Errorf("valid key refused: %v", err)
	}
	for name, bad := range map[string]string{
		"empty":              "",
		"short":              "AAAA",
		"newline injection":  "6NB6/mPLDnwJZIrYASFuEgJWmDqEzQZkbwqiR2JbYUM=\nevil",
		"not base64":         strings.Repeat("!", 44),
		"error message":      "wg: interface wg0 does not exist..............",
		"right length wrong": strings.Repeat("A", 43) + "!",
	} {
		if err := CheckKey(bad); err == nil {
			t.Errorf("%s: %q should have been refused", name, bad)
		}
	}
}

func TestParsePeers(t *testing.T) {
	got := parsePeers("150 6NB6/mPLDnwJZIrYASFuEgJWmDqEzQZkbwqiR2JbYUM=\n\n152 6NB6/mPLDnwJZIrYASFuEgJWmDqEzQZkbwqiR2JbYUM=\n")
	if len(got) != 2 || !got["150"] || !got["152"] {
		t.Errorf("parsePeers = %v, want {150,152}", got)
	}
}
