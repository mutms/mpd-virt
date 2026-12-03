// Package sshconfig maintains one static managed block in ~/.ssh/config, so
// `ssh mpd-<NNN>` reaches any VM by its mDNS name:
//
//	# >>> mpd-virt (managed) >>>
//	Host mpd-???
//	    HostName %h.local
//	    UserKnownHostsFile "~/.mpd-virt/known_hosts/%n"
//	# <<< mpd-virt <<<
//
// Nothing in it changes per VM: avahi in the VM answers mpd-<NNN>.local
// wherever the runtime put it, and %n picks the VM's own pin file, so a VM
// needs no block of its own. No User: the VM's dev user is the Mac's own.
// Host keys are stored under mpd-<NNN>.local (the HostName, no
// HostKeyAlias), the same name mpd-virt's own ssh pins them under; the
// developer's ~/.ssh/known_hosts is never written.
//
// MPD_VIRT_TEST_SSH_CONFIG points the block at another file — a test-only
// escape hatch that keeps the suite off the real ~/.ssh/config.
package sshconfig

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

// Path is the ssh config file mpd-virt manages (or $MPD_VIRT_TEST_SSH_CONFIG).
func Path() string {
	if p := os.Getenv("MPD_VIRT_TEST_SSH_CONFIG"); p != "" {
		return p
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".ssh", "config")
}

const (
	beginMarker = "# >>> mpd-virt (managed) >>>"
	endMarker   = "# <<< mpd-virt <<<"
)

func render() string {
	return strings.Join([]string{
		beginMarker,
		"Host mpd-???",
		"    HostName %h.local",
		// Quoted: ssh splits this value on whitespace, and a home directory
		// may contain a space.
		"    UserKnownHostsFile \"" + filepath.Join(paths.KnownHostsDir(), "%n") + "\"",
		endMarker,
	}, "\n")
}

// Write inserts (or replaces) the block, creating ~/.ssh and the config file
// if missing, and drops the per-VM blocks older versions wrote. Idempotent.
func Write() error {
	if err := ensureFile(); err != nil {
		return err
	}
	cur, err := os.ReadFile(Path())
	if err != nil {
		return err
	}
	rebuilt := stripAll(string(cur))
	if rebuilt != "" {
		rebuilt += "\n\n"
	}
	rebuilt += render() + "\n"
	if rebuilt == string(cur) {
		return nil
	}
	return os.WriteFile(Path(), []byte(rebuilt), 0o600)
}

// Strip removes the block (and any old per-VM ones). No-op if absent.
func Strip() error {
	cur, err := os.ReadFile(Path())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	stripped := stripAll(string(cur))
	if stripped == string(cur) {
		return nil
	}
	return os.WriteFile(Path(), []byte(stripped), 0o600)
}

// stripAll removes the block and every per-VM block older versions wrote.
func stripAll(contents string) string {
	contents = stripBlock(contents, beginMarker, endMarker)
	for n := vmid.Min; n <= vmid.Max; n++ {
		name := vmid.ID(n).Name()
		contents = stripBlock(contents, "# >>> "+name+" (managed by mpd-virt) >>>", "# <<< "+name+" <<<")
	}
	return contents
}

// stripBlock removes one marked block and collapses the blank lines left
// behind, so repeated write/strip cycles keep the file tidy.
func stripBlock(contents, begin, end string) string {
	var out []string
	inside := false
	for _, line := range strings.Split(contents, "\n") {
		switch {
		case !inside && strings.Contains(line, begin):
			inside = true
		case inside && strings.Contains(line, end):
			inside = false
		case inside:
			// drop
		default:
			out = append(out, line)
		}
	}
	var collapsed []string
	for _, line := range out {
		if line == "" && len(collapsed) > 0 && collapsed[len(collapsed)-1] == "" {
			continue
		}
		collapsed = append(collapsed, line)
	}
	for len(collapsed) > 0 && collapsed[len(collapsed)-1] == "" {
		collapsed = collapsed[:len(collapsed)-1]
	}
	return strings.Join(collapsed, "\n")
}

func ensureFile() error {
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		return err
	}
	if _, err := os.Stat(Path()); os.IsNotExist(err) {
		return os.WriteFile(Path(), nil, 0o600)
	}
	return nil
}
