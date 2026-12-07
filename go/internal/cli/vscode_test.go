package cli

import (
	"os"
	"testing"

	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

// The VS Code pin is the VM's pin under vscode.vm.<NNN>.mpd.test.
func TestPinVSCodeHost(t *testing.T) {
	t.Setenv("MPD_VIRT_TEST_ROOT", t.TempDir())
	id := vmid.ID(200)
	pin := "mpd-200.mpdvm.test ssh-ed25519 AAAAkey1\n|1|salt|hash ecdsa-sha2-nistp256 AAAAkey2\n"
	if err := os.WriteFile(paths.EnsureKnownHosts(id), []byte(pin), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pinVSCodeHost(id); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(paths.VSCodeKnownHosts(id))
	if err != nil {
		t.Fatal(err)
	}
	want := "vscode.vm.200.mpd.test ssh-ed25519 AAAAkey1\nvscode.vm.200.mpd.test ecdsa-sha2-nistp256 AAAAkey2\n"
	if string(got) != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
