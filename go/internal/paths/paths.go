// Package paths holds the host-side filesystem locations mpd-virt owns
// under ~/.mpd-virt/.
//
// MPD_VIRT_TEST_ROOT relocates the whole tree — a test-only escape hatch (the
// TEST in the name says so) that keeps the suite out of the developer's real
// ~/.mpd-virt. It is not a supported way to run mpd-virt; production always
// uses ~/.mpd-virt.
package paths

import (
	"os"
	"path/filepath"

	"github.com/mutms/mpd-virt/go/internal/vmid"
)

// Root is ~/.mpd-virt (or $MPD_VIRT_TEST_ROOT) — everything mpd-virt owns on
// the host. Holds conf/ (identity, survives remove) and per-VM dirs.
func Root() string {
	if r := os.Getenv("MPD_VIRT_TEST_ROOT"); r != "" {
		return r
	}
	return filepath.Join(home(), ".mpd-virt")
}

// Conf is ~/.mpd-virt/conf — identity that survives `remove` (CA, certs).
func Conf() string { return filepath.Join(Root(), "conf") }

// CARoot is ~/.mpd-virt/conf/caroot — the root CA keypair.
func CARoot() string { return filepath.Join(Conf(), "caroot") }

// Config is ~/.mpd-virt/config.json — mpd-virt's own host-side settings
// (oci_mirror_location today). Hand-written by the developer, JSON so it reviews
// cleanly like vm.json; at the root rather than conf/, which is for what
// mpd-virt generates, not what you edit.
func Config() string { return filepath.Join(Root(), "config.json") }

// Assets is ~/.mpd-virt/assets — the developer's own tools and files,
// overlaid onto mpd's own tree at /opt/mpd/assets on every VM (vm/bin on
// PATH, like mpd's own tools). Optional: absent means
// mpd-virt pushes nothing and leaves whatever a VM already has. This Mac is
// the source of truth; the in-VM copy is dev-owned and replaced on overlay.
func Assets() string { return filepath.Join(Root(), "assets") }

// Installers is ~/.mpd-virt/installers — large third-party payloads, in
// per-architecture subdirectories; only installers/arm64 is pushed (Apple
// silicon VMs). Separate from Assets: an IDE backend is gigabytes.
func Installers() string { return filepath.Join(Root(), "installers") }

// Certs is ~/.mpd-virt/certs — leaf certificates `mpd-virt cert` issues for
// machines outside the VMs, <name>.pem and <name>-key.pem. Owner-only like
// the rest of the tree.
func Certs() string { return filepath.Join(Root(), "certs") }

// InstallersFor is the directory pushed to a VM of the given architecture.
func InstallersFor(arch string) string { return filepath.Join(Installers(), arch) }

// VMEnv is the developer's own general environment file, pushed into every
// VM at /var/lib/mpd/env/vm.env and sourced into its shells (ambient env,
// not an mpd.env config layer). Optional, like Assets: an absent file means
// mpd-virt pushes nothing and leaves whatever a VM already has.
//
// At the root rather than under conf/ because they are the developer's files
// to write, not identity mpd-virt generates and manages on their behalf.
func VMEnv() string { return filepath.Join(Root(), "vm.env") }

// LLMToken optionally holds the LLM server's API key, one line, written by
// the developer. mpd-llm adds it to the requests it forwards from the VMs,
// so the key never leaves this Mac.
func LLMToken() string { return filepath.Join(Root(), "llm-token") }

// LLMConfig is ~/.mpd-virt/llm.json — optional, written by the developer:
// which models and LoRAs mpd-llm shows each VM.
func LLMConfig() string { return filepath.Join(Root(), "llm.json") }

// LLMDir is ~/.mpd-virt/llm — the developer's canned model lists, named by
// "replace" in LLMConfig.
func LLMDir() string { return filepath.Join(Root(), "llm") }

// VMDir is ~/.mpd-virt/<NNN> — per-VM bookkeeping.
func VMDir(id vmid.ID) string { return filepath.Join(Root(), id.String()) }

// VMRecord is ~/.mpd-virt/<NNN>/vm.json — the VM's registry record (identity,
// address, extra authorized keys), a pretty-printed
// JSON mirror of the internal registry.Entry so it opens and reviews cleanly
// in a Finder/editor. The one per-VM file OpenSSH must read raw is known_hosts;
// the CA lives beside this in ca/. See the layout in AGENTS.md.
func VMRecord(id vmid.ID) string { return filepath.Join(VMDir(id), "vm.json") }

// KnownHostsDir is ~/.mpd-virt/known_hosts — one file per VM, named
// mpd-<NNN>, so the static ssh-config block can find it as %n.
func KnownHostsDir() string { return filepath.Join(Root(), "known_hosts") }

// KnownHosts is a VM's pinned ssh host key, recorded on first contact
// under mpd-<NNN>.mpdvm.test and refused if it ever changes. remove deletes it,
// so a VM created again at the same id is a fresh first contact.
func KnownHosts(id vmid.ID) string { return filepath.Join(KnownHostsDir(), id.Name()) }

// VSCodeKnownHosts is the same pin under vscode.vm.<NNN>.mpd.test, the name
// the static vscode block finds as %n. Copied from KnownHosts on create
// and start; remove deletes it.
func VSCodeKnownHosts(id vmid.ID) string {
	return filepath.Join(KnownHostsDir(), VSCodeHost(id))
}

// VSCodeHost is the VM's VS Code door: vscode.vm.<NNN>.mpd.test.
func VSCodeHost(id vmid.ID) string { return "vscode.vm." + id.Zone() }

// MPDKey is ~/.ssh/mpd_key, your optional key for mpd VMs (and, your choice,
// git hosts). When its .pub exists, every VM authorizes it and the vscode
// ssh-config block logs in and forwards with it alone.
func MPDKey() string { return filepath.Join(home(), ".ssh", "mpd_key") }

// MPDAgent is the socket of the agent that holds only MPDKey.
func MPDAgent() string { return filepath.Join(Root(), "mpd-agent.sock") }

// EnsureKnownHosts is KnownHosts with its directory created: ssh records a
// first-contact key into the file but never creates parent directories.
func EnsureKnownHosts(id vmid.ID) string {
	_ = os.MkdirAll(KnownHostsDir(), 0o700)
	return KnownHosts(id)
}

// EnsurePrivate walks ~/.mpd-virt and drops group/other permission bits
// everywhere: directories to 0700, regular files to owner-only (keeping the
// owner's execute bit — assets bin/ scripts carry it into the VMs). Nothing
// under the root is meant to be readable by another user — the CA keys
// outright must not be. Run on every invocation; errors
// are ignored (a root-owned stray should not brick the CLI) and non-regular
// files are left alone.
func EnsurePrivate() {
	root := Root()
	if _, err := os.Stat(root); err != nil {
		return
	}
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		switch {
		case d.IsDir():
			_ = os.Chmod(p, 0o700)
		case d.Type().IsRegular():
			info, err := d.Info()
			if err != nil {
				return nil
			}
			mode := info.Mode().Perm()&0o700 | 0o600
			if mode != info.Mode().Perm() {
				_ = os.Chmod(p, mode)
			}
		}
		return nil
	})
}

func home() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return ""
}
