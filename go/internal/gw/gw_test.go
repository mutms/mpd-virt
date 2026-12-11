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

func TestParseStatus(t *testing.T) {
	got := parseStatus("150 peer\n\n152 peer locked proxied\n160 locked\n")
	want := map[string]VMState{
		"150": {Peer: true},
		"152": {Peer: true, Locked: true, Proxied: true},
		"160": {Locked: true},
	}
	if len(got) != len(want) {
		t.Fatalf("parseStatus = %v", got)
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s: %+v, want %+v", id, got[id], w)
		}
	}
}
