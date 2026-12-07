package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/mutms/mpd-virt/go/internal/exec"
	"github.com/mutms/mpd-virt/go/internal/host"
	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

// vmTarget is the one way the cli package reaches a VM: user@ip with the
// VM's host key pinned in ~/.mpd-virt/known_hosts/mpd-<NNN> under
// mpd-<NNN>.mpdvm.test, the name `ssh mpd-<NNN>` looks it up by. First contact records
// the key (accept-new); any later change is refused, which is the property
// create and update lean on — they push CA material to
// whatever answers, so "whatever answers" must be provably the same VM
// every time after the first.
//
// It logs in with ~/.ssh/mpd_key alone, like `ssh mpd-<NNN>`, after loading
// it into the mpd agent: batch ssh cannot ask for a passphrase.
func vmTarget(ctx context.Context, id vmid.ID, ip string) (host.Target, error) {
	if _, err := mpdPubKey(); err != nil {
		return host.Target{}, err
	}
	if err := loadMPDKey(ctx); err != nil {
		return host.Target{}, fmt.Errorf("mpd_key: %w", err)
	}
	return host.Target{
		User:           devUser(),
		Host:           ip,
		KnownHostsFile: paths.EnsureKnownHosts(id),
		HostKeyAlias:   id.DNSName(),
		IdentityFile:   paths.MPDKey(),
		IdentityAgent:  paths.MPDAgent(),
	}, nil
}

// printHostKeyFingerprint shows the pinned key for a VM's alias — the
// create-time companion of first-contact pinning: TOFU is only as good as
// the developer's chance to compare the fingerprint against the VM's
// console, so print it while they are looking.
func printHostKeyFingerprint(ctx context.Context, id vmid.ID) {
	r, err := exec.Capture(ctx, exec.Cmd{
		Name: "ssh-keygen", Args: []string{"-l", "-f", paths.KnownHosts(id)},
	})
	if err != nil || r.Failed() {
		return // best-effort: no fingerprint is a cosmetic loss, not a failure
	}
	// The file holds this VM alone, and its names may be hashed
	// (HashKnownHosts), so every line is this VM's.
	for _, line := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
		if f := strings.Fields(line); len(f) >= 2 {
			fmt.Printf("  ✓ host key pinned: %s %s\n", f[1], f[len(f)-1])
		}
	}
}
