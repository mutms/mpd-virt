// Package sshconfig adds mpd-virt's two static blocks to ~/.ssh/config:
//
//	Host mpd-???
//	    HostName %h.local
//	    UserKnownHostsFile "~/.mpd-virt/known_hosts/%n"
//
//	Host vscode.vm.???
//	    HostName %h.mpd.test
//	    ... vscode-start
//
// With ~/.ssh/mpd_key.pub, both also log in with that key alone, through
// its own agent. A block is appended only when its Host line is missing;
// after that the file is yours and mpd-virt never edits it. Nothing in either
// block is per VM: %n picks the VM's own pin file. See AGENTS.md, "ssh-config".
//
// MPD_VIRT_TEST_SSH_CONFIG points the blocks at another file — a test-only
// escape hatch that keeps the suite off the real ~/.ssh/config.
package sshconfig

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/mutms/mpd-virt/go/internal/paths"
)

// Path is the ssh config file mpd-virt writes to (or $MPD_VIRT_TEST_SSH_CONFIG).
func Path() string {
	if p := os.Getenv("MPD_VIRT_TEST_SSH_CONFIG"); p != "" {
		return p
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".ssh", "config")
}

// Hosts are the Host lines of the blocks, in the order they are written.
var Hosts = []string{"Host mpd-???", "Host vscode.vm.???"}

// quote wraps a path: ssh splits values on whitespace, and a home
// directory may contain a space.
func quote(p string) string { return "\"" + p + "\"" }

func blocks() []string {
	knownHosts := quote(filepath.Join(paths.KnownHostsDir(), "%n"))
	return []string{
		strings.Join(append([]string{
			Hosts[0],
			"    HostName %h.local",
			"    UserKnownHostsFile " + knownHosts,
		}, keyLines()...), "\n"),
		// %h, the full name: the pin file is named after it.
		strings.Join(append(append([]string{
			Hosts[1],
			"    HostName %h.mpd.test",
			"    UserKnownHostsFile " + quote(filepath.Join(paths.KnownHostsDir(), "%h")),
		}, keyLines()...),
			"    ForwardAgent no",
			"    RemoteCommand /opt/mpd/assets/vm/bin/vscode-start",
			"    RequestTTY yes",
		), "\n"),
	}
}

// keyLines uses ~/.ssh/mpd_key alone, through its own agent, when you have
// one: a forwarded agent then carries that key and nothing else. Without
// it, your default keys and agent apply.
func keyLines() []string {
	if _, err := os.Stat(paths.MPDKey() + ".pub"); err != nil {
		return nil
	}
	return []string{
		"    IdentityFile " + quote(paths.MPDKey()),
		"    IdentitiesOnly yes",
		"    IdentityAgent " + quote(paths.MPDAgent()),
		"    AddKeysToAgent yes",
	}
}

// Write appends every block whose Host line is not in the file yet,
// creating ~/.ssh and the file if missing. Idempotent.
func Write() error {
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		return err
	}
	cur, err := os.ReadFile(Path())
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	have := map[string]bool{}
	for _, line := range strings.Split(string(cur), "\n") {
		have[strings.TrimSpace(line)] = true
	}
	out := strings.TrimRight(string(cur), "\n")
	added := false
	for i, b := range blocks() {
		if have[Hosts[i]] {
			continue
		}
		if out != "" {
			out += "\n\n"
		}
		out += b
		added = true
	}
	if !added {
		return nil
	}
	return os.WriteFile(Path(), []byte(out+"\n"), 0o600)
}
