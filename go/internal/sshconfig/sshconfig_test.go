package sshconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func useTempConfig(t *testing.T) string {
	t.Helper()
	t.Setenv("MPD_VIRT_TEST_ROOT", t.TempDir())
	path := filepath.Join(t.TempDir(), "config")
	t.Setenv("MPD_VIRT_TEST_SSH_CONFIG", path)
	return path
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// One static stanza for every VM: the mDNS name, and the pin file chosen
// by the alias typed.
func TestWriteRendersStaticStanza(t *testing.T) {
	path := useTempConfig(t)
	if err := Write(); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	for _, want := range []string{
		"Host mpd-???\n",
		"    HostName %h.local\n",
		"/known_hosts/%n\"\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("config missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "HostKeyAlias") || strings.Contains(got, "    User ") {
		t.Errorf("no HostKeyAlias (keys are stored under the HostName), no User\n%s", got)
	}

	// Idempotent: a second write leaves exactly one block.
	if err := Write(); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(read(t, path), beginMarker); n != 1 {
		t.Errorf("%d blocks after two writes, want 1", n)
	}
}

// Per-VM blocks from older versions go; everything else stays.
func TestWriteDropsLegacyBlocksKeepsForeign(t *testing.T) {
	path := useTempConfig(t)
	old := "Host forge\n    HostName 10.0.0.5\n\n" +
		"# >>> mpd-141 (managed by mpd-virt) >>>\nHost mpd-141 10.1.1.141\n    HostName 10.1.1.141\n# <<< mpd-141 <<<\n"
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Write(); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	if strings.Contains(got, "mpd-141") {
		t.Errorf("legacy block kept:\n%s", got)
	}
	if !strings.Contains(got, "Host forge\n    HostName 10.0.0.5\n") {
		t.Errorf("foreign host lost:\n%s", got)
	}

	if err := Strip(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); got != "Host forge\n    HostName 10.0.0.5" {
		t.Errorf("after Strip:\n%q", got)
	}
}
