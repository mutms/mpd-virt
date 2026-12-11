package vmlog

import (
	"net/netip"
	"os"
	"strings"
	"testing"
)

func TestClean(t *testing.T) {
	if got := Clean("GET /x?reason=a\x1b[31mb\r\nForged: line"); strings.ContainsAny(got, "\x1b\r\n") {
		t.Errorf("control bytes survived: %q", got)
	}
	if got := Clean("caf\xc3\xa9"); got != "caf??" {
		t.Errorf("non-ASCII: %q", got)
	}
	long := strings.Repeat("a", 5000)
	if got := Clean(long); len(got) != maxLine+3 || !strings.HasSuffix(got, "...") {
		t.Errorf("long line not capped: %d", len(got))
	}
	if got := Clean("ends with ???"); got != "ends with ???" {
		t.Errorf("short line changed: %q", got)
	}
}

func TestIDFromAddr(t *testing.T) {
	for addr, want := range map[string]string{
		"10.162.0.141":  "141",
		"10.163.141.7":  "141",
		"10.163.254.1":  "254",
		"10.162.0.1":    "",
		"10.163.99.2":   "",
		"10.161.0.20":   "",
		"192.168.1.141": "",
	} {
		got, ok := IDFromAddr(netip.MustParseAddr(addr))
		if got != want || ok != (want != "") {
			t.Errorf("%s: got %q %v, want %q", addr, got, ok, want)
		}
	}
}

func TestAppendRotateRead(t *testing.T) {
	Dir = t.TempDir()
	if err := Append("141", "locked: %s", "x\ny"); err != nil {
		t.Fatal(err)
	}
	out, _ := Read("141")
	if strings.Count(out, "\n") != 1 || !strings.Contains(out, "locked: x?y") {
		t.Errorf("log %q", out)
	}
	if err := os.WriteFile(path("141"), make([]byte, maxSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = Append("141", "after rotation")
	if fi, err := os.Stat(path("141")); err != nil || fi.Size() > 100 {
		t.Errorf("not rotated")
	}
	if out, _ := Read("150"); out != "" {
		t.Errorf("missing log should read empty, got %q", out)
	}
}
