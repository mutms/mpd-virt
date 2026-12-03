package cli

import (
	"context"
	"fmt"
	"os/user"
	"strings"

	"github.com/mutms/mpd-virt/go/internal/backend"
	"github.com/mutms/mpd-virt/go/internal/ca"
	"github.com/mutms/mpd-virt/go/internal/host"
	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/sshconfig"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

// bootstrapRef selects mpd's bootstrap scripts — the three steps piped
// straight from GitHub into bash with passwordless sudo behind them, before
// any checkout exists on the VM to audit.
//
// TODO(release): pin this to a reviewed commit hash before the first public
// release, and bump it deliberately from then on — together with
// MPD_BOOTSTRAP_REF in container/Containerfile — like the cloud-image pin, so
// what runs is exactly what was reviewed, not whatever `main` holds at that
// instant. While mpd is in active development, a commit pin means every
// bootstrap change has to be re-pinned here AND the binary rebuilt/reinstalled
// to match, which costs more than it buys; so it tracks `main` for now. The
// clone itself and `update` already track mpd's main regardless (see
// docs/security.md), so this only widens an existing trust decision.
const bootstrapRef = "main"

// bootstrapBaseURL is where the bootstrap steps are fetched from, at the
// pinned ref. Step 30 lands the checkout; everything after runs from it.
const bootstrapBaseURL = "https://raw.githubusercontent.com/mutms/mpd/" + bootstrapRef + "/bootstrap"

// bootstrapStep fetches one step at the pinned ref and runs it. Fetched to
// a file first: `bash <(wget …)` turns a failed download into an empty
// script that exits 0, and the whole bootstrap silently does nothing.
func bootstrapStep(script string) string {
	url := bootstrapBaseURL + "/" + script
	return "f=$(mktemp) && wget -qO \"$f\" " + url + " && bash \"$f\"; rc=$?; rm -f \"$f\"; exit $rc"
}

// defaultUser mirrors the proposal's rule: the VM's dev user defaults to
// `whoami`, which is what mpd's own identity detection uses.
func defaultUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return "skodak"
}

func runAdopt(ctx context.Context, id vmid.ID, ip, username string, be backend.Backend) error {
	if strings.ContainsAny(username, " \t\"") || username == "" {
		// Checked up front: the same rule sshconfig.Write enforces at the
		// end, but failing after the full bootstrap would waste ten minutes.
		return fmt.Errorf("invalid --username %q", username)
	}
	t := vmTarget(id, username, ip)
	fmt.Printf("adopt %s at %s@%s  (backend=%s, zone=%s)\n\n",
		id.Name(), username, ip, be, id.Zone())

	// --- Identity conformance. Key auth + hostname are two independent
	//     confirmations that the vm here is the one meant; refuse on any
	//     mismatch. mpd need NOT be present — adoption installs it.
	//     The first contact records the vm's host key into
	//     ~/.mpd-virt/<NNN>/known_hosts (under the alias mpd-<NNN>); every
	//     later connection — this run's and every verb after — refuses a
	//     changed key. The fingerprint is printed so it can be compared
	//     against the vm's console while the adoption is fresh.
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
		return fmt.Errorf("hostname mismatch: vm at %s calls itself %q, expected %q — refusing", ip, got, id.Name())
	}
	pass("hostname " + got)

	if r, err := t.Run(ctx, "sudo -n true"); err != nil {
		return err
	} else if r.Failed() {
		return fmt.Errorf("passwordless sudo not available for %s@%s", username, ip)
	}
	pass("passwordless sudo")

	osID, err := t.Line(ctx, ". /etc/os-release && printf '%s %s' \"$ID\" \"$VERSION_CODENAME\"")
	if err != nil {
		return err
	}
	if osID != "debian trixie" {
		return fmt.Errorf("OS mismatch: %q, expected \"debian trixie\"", osID)
	}
	pass("Debian Trixie")

	// --- Per-VM CA generated on the Mac. Root key stays here; the
	//     intermediate is name-constrained to this vm's zone.
	if err := ca.LoadOrGenerateRoot(); err != nil {
		return fmt.Errorf("root CA: %w", err)
	}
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

	// The developer's own assets, if they keep any. Best-effort: unlike the
	// CA and the LAN names, nothing mpd-virt does depends on them.
	syncAssets(ctx, t, id.String())

	// The arch-matched third-party installers, if any. Same best-effort
	// footing as the assets above.
	syncInstallers(ctx, t, string(be), id.String())

	// Their MPD_* defaults, same deal — and before the `mpd --vm-setup`
	// below, which seeds that same path from mpd's own template only when
	// nothing is there. Pushing first means an adopted vm starts out
	// already agreeing with every other vm this Mac owns.
	syncEnv(ctx, t, id.String())

	// Point podman at the configured OCI pull-through cache, if any. Before
	// `mpd --vm-setup` on purpose: its base-image pre-warm is then the first
	// pull to ride the cache.
	syncOCIMirror(ctx, t, string(be), id.String())

	// mpd derives its identity from the hostname (mpd-<NNN>) and reads its
	// own IP off the interface.
	if err := step(ctx, t, "mpd --vm-setup", "/opt/mpd/bin/mpd --vm-setup"); err != nil {
		return err
	}

	// --- Record the adopted vm (host-side).
	if err := registry.Save(registry.Entry{ID: id, IP: ip, User: username, Backend: string(be)}); err != nil {
		return fmt.Errorf("registry: %w", err)
	}
	pass("registry " + paths.VMRecord(id))
	// Populate the note now so the fresh record already reads like something,
	// not only after the first `list`. Best-effort and proxmox-only in practice.
	syncNotes(ctx, id, be)
	if err := sshconfig.Write(id, ip, username); err != nil {
		return fmt.Errorf("ssh config: %w", err)
	}
	pass("~/.ssh/config block  (ssh " + id.Name() + " → the VM)")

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
