package cli

import (
	"context"
	"fmt"
	"os"
	"os/user"

	"github.com/mutms/mpd-virt/go/internal/ca"
	"github.com/mutms/mpd-virt/go/internal/host"
	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/sshconfig"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

// bootstrapRef is the mpd ref `update` fetches bootstrap step 20 from. It
// tracks main while mpd is in active development: `mpd --vm-upgrade` pulls
// main anyway, so a pin here would only widen an existing trust decision.
// TODO(release): pin to a reviewed commit for the first public release.
const bootstrapRef = "main"

const bootstrapBaseURL = "https://raw.githubusercontent.com/mutms/mpd/" + bootstrapRef + "/bootstrap"

// bootstrapStep fetches one step at the pinned ref and runs it. Fetched to
// a file first: `bash <(wget …)` turns a failed download into an empty
// script that exits 0, and the whole bootstrap silently does nothing.
func bootstrapStep(script string) string {
	url := bootstrapBaseURL + "/" + script
	return "f=$(mktemp) && wget -qO \"$f\" " + url + " && bash \"$f\"; rc=$?; rm -f \"$f\"; exit $rc"
}

// devUser is the VM's dev user: the Mac's own, which is also what
// `ssh mpd-<NNN>` logs in as.
func devUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return os.Getenv("USER")
}

// setupVM takes a VM create has just started over ssh: it checks that the
// machine answering is the VM meant, pushes the CA and the developer's own
// files, runs `mpd --vm-setup`, and records the VM.
func setupVM(ctx context.Context, id vmid.ID, ip string) error {
	t := vmTarget(id, ip)
	fmt.Printf("set up %s at %s  (zone %s)\n\n", id.Name(), ip, id.Zone())

	// Key auth and hostname confirm that this is the VM meant. First contact
	// pins its host key; every later connection refuses a changed one. The
	// fingerprint is printed for comparison with the VM's console.
	if err := t.CheckReachable(ctx); err != nil {
		return err
	}
	pass("SSH key auth")
	printHostKeyFingerprint(ctx, id)

	got, err := t.Line(ctx, "hostname")
	if err != nil {
		return err
	}
	if got != id.Name() {
		return fmt.Errorf("hostname mismatch: the VM at %s calls itself %q, expected %q — refusing", ip, got, id.Name())
	}
	pass("hostname " + got)

	// The per-VM CA, name-constrained to this VM's zone; the root key stays
	// on the Mac.
	if err := ca.LoadOrGenerateVM(id); err != nil {
		return fmt.Errorf("per-VM CA: %w", err)
	}
	pass("per-VM CA generated (" + id.Zone() + " only)")

	// The CA push needs /var/lib/mpd, which create made dev-owned.
	const caDir = "/var/lib/mpd/conf/caroot"
	for _, p := range []struct{ local, remote, mode string }{
		{ca.RootCertPath(), caDir + "/rootCA.pem", "0644"},
		{ca.VMCertPath(id), caDir + "/vmCA.pem", "0644"},
		{ca.VMKeyPath(id), caDir + "/vmCA-key.pem", "0600"},
	} {
		if err := t.Install(ctx, p.local, p.remote, p.mode); err != nil {
			return fmt.Errorf("push CA: %w", err)
		}
	}
	pass("per-VM CA pushed → " + caDir)

	// The developer's own files, best-effort, before `mpd --vm-setup` so it
	// starts from them; the mirror first so vm-setup's image pulls ride it.
	syncAssets(ctx, t, id.String())
	syncInstallers(ctx, t, id.String())
	syncEnv(ctx, t, id.String())
	syncOCIMirror(ctx, t, id.String())

	// mpd derives its identity from the hostname (mpd-<NNN>).
	if err := step(ctx, t, "mpd --vm-setup", "/opt/mpd/bin/mpd --vm-setup"); err != nil {
		return err
	}

	if err := registry.Save(registry.Entry{ID: id, IP: ip}); err != nil {
		return fmt.Errorf("registry: %w", err)
	}
	pass("registry " + paths.VMRecord(id))
	if err := sshconfig.Write(); err != nil {
		return fmt.Errorf("ssh config: %w", err)
	}
	pass("~/.ssh/config  (ssh " + id.Name() + " → " + id.LocalName() + ")")

	// create registered the VM with gw before vm-setup brought wg0 up.
	verifyReachable(ctx, id)
	checkCATrust(ctx, id)
	verifyTestSite(ctx, id)

	fmt.Printf("\n✓ %s created.\n", id.Name())
	return nil
}

// step runs one streamed bootstrap command, printing a heading and
// failing on a non-zero remote exit.
func step(ctx context.Context, t host.Target, title, remote string) error {
	fmt.Printf("\n▶ %s\n", title)
	code, err := t.Stream(ctx, remote)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("%s failed (exit %d)", title, code)
	}
	return nil
}

func pass(msg string) { fmt.Printf("  ✓ %s\n", msg) }
