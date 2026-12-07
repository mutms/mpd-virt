package sshconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func useTempConfig(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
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

// Both static blocks, written once.
func TestWriteAddsBothBlocksOnce(t *testing.T) {
	path := useTempConfig(t)
	if err := Write(); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	for _, want := range []string{
		"Host mpd-???\n",
		"    HostName %h.local\n",
		"/known_hosts/%n\"\n",
		"Host vscode.vm.???\n",
		"    HostName %h.mpd.test\n",
		"/known_hosts/%h\"\n",
		"    ForwardAgent no\n",
		"    RemoteCommand /opt/mpd/assets/vm/bin/vscode-start\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("config missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "IdentityFile") {
		t.Errorf("no mpd_key, yet the block names one:\n%s", got)
	}
	if err := Write(); err != nil {
		t.Fatal(err)
	}
	if again := read(t, path); again != got {
		t.Errorf("second write changed the file:\n%s", again)
	}
}

// A block whose Host line is present is left as the developer has it;
// only the missing one is appended, after everything else.
func TestWriteKeepsExistingBlocks(t *testing.T) {
	path := useTempConfig(t)
	old := "Host forge\n    HostName 10.0.0.5\n\nHost mpd-???\n    HostName %h.local\n    User me\n"
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Write(); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	if !strings.HasPrefix(got, strings.TrimRight(old, "\n")+"\n\nHost vscode.vm.???\n") {
		t.Errorf("existing content changed or block misplaced:\n%s", got)
	}
	if n := strings.Count(got, "Host mpd-???"); n != 1 {
		t.Errorf("%d mpd-??? blocks, want 1:\n%s", n, got)
	}
}

// With ~/.ssh/mpd_key.pub, both blocks use that key alone, through its own
// agent.
func TestWriteUsesMPDKey(t *testing.T) {
	path := useTempConfig(t)
	home := os.Getenv("HOME")
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ssh", "mpd_key.pub"), []byte("ssh-ed25519 AAAA x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Write(); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	if n := strings.Count(got, "    IdentityAgent "); n != 2 {
		t.Errorf("%d blocks use the mpd agent, want both:\n%s", n, got)
	}
	for _, want := range []string{
		"    IdentityFile \"" + filepath.Join(home, ".ssh", "mpd_key") + "\"\n",
		"    IdentitiesOnly yes\n",
		"/mpd-agent.sock\"\n",
		"    AddKeysToAgent yes\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("config missing %q:\n%s", want, got)
		}
	}
}
