package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mutms/mpd-virt/go/internal/paths"
)

// State without a registry entry — an unfinished create's CA, a stale host
// key pin — is deleted without asking.
func TestUnfinishedCreateStateIsCleared(t *testing.T) {
	t.Setenv("MPD_VIRT_TEST_ROOT", t.TempDir())
	id := mustID(t, "158")

	if err := os.MkdirAll(filepath.Join(paths.VMDir(id), "ca"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.EnsureKnownHosts(id), []byte("mpd-158.mpdvm.test ssh-ed25519 AAAAstale\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := clearLeftoverState(id); err != nil {
		t.Fatalf("clearLeftoverState: %v", err)
	}
	for _, p := range []string{paths.VMDir(id), paths.KnownHosts(id)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still there, want it deleted", p)
		}
	}
}

// An existing VM is not create's to discard.
func TestExistingVMIsRefused(t *testing.T) {
	t.Setenv("MPD_VIRT_TEST_ROOT", t.TempDir())
	id := mustID(t, "158")

	dir := paths.VMDir(id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vm.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := clearLeftoverState(id)
	if err == nil {
		t.Fatal("clearLeftoverState returned nil, want a refusal")
	}
	if !strings.Contains(err.Error(), "mpd-virt remove 158") {
		t.Errorf("error does not name the fix: %v", err)
	}
	if _, statErr := os.Stat(dir); statErr != nil {
		t.Error("refusal must not remove anything")
	}
}

// The normal case.
func TestNoStateIsFine(t *testing.T) {
	t.Setenv("MPD_VIRT_TEST_ROOT", t.TempDir())
	if err := clearLeftoverState(mustID(t, "158")); err != nil {
		t.Errorf("clearLeftoverState on a clean number: %v", err)
	}
}
