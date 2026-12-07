package cli

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"github.com/mutms/mpd-virt/go/internal/exec"
	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

// setupVSCode pins the VM's host key under its VS Code name. Best-effort:
// a failure warns and never fails a verb. Runs after first contact.
func setupVSCode(id vmid.ID) {
	if err := pinVSCodeHost(id); err != nil {
		fmt.Printf("  ⚠ VS Code host key pin: %v\n", err)
	}
}

// loadMPDKey starts the mpd agent if needed and adds ~/.ssh/mpd_key to it
// when the agent holds no key. ssh-add asks for the passphrase on the
// terminal.
func loadMPDKey(ctx context.Context) error {
	if err := ensureMPDAgent(ctx); err != nil {
		return err
	}
	env := []string{"SSH_AUTH_SOCK=" + paths.MPDAgent()}
	r, err := exec.Capture(ctx, exec.Cmd{Name: "ssh-add", Args: []string{"-l"}, Env: env})
	if err != nil {
		return err
	}
	if r.Code == 0 {
		return nil
	}
	code, err := exec.Run(ctx, exec.Cmd{Name: "ssh-add", Args: []string{paths.MPDKey()}, Env: env})
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("ssh-add %s failed", paths.MPDKey())
	}
	return nil
}

// ensureMPDAgent starts an agent on MPDAgent unless one answers. It lives
// until logout; the next create or start brings it back. ssh adds the key
// on first use (AddKeysToAgent in the vscode block).
func ensureMPDAgent(ctx context.Context) error {
	if c, err := net.DialTimeout("unix", paths.MPDAgent(), time.Second); err == nil {
		_ = c.Close()
		return nil
	}
	_ = os.Remove(paths.MPDAgent())
	r, err := exec.Capture(ctx, exec.Cmd{Name: "ssh-agent", Args: []string{"-a", paths.MPDAgent()}})
	if err != nil {
		return err
	}
	if r.Failed() {
		return fmt.Errorf("ssh-agent: %s", strings.TrimSpace(r.Stderr))
	}
	pass("mpd_key agent started: " + paths.MPDAgent())
	return nil
}

// pinVSCodeHost copies the VM's pin under its VS Code name. It is the same
// sshd, reached through the gateway instead of the link.
func pinVSCodeHost(id vmid.ID) error {
	b, err := os.ReadFile(paths.KnownHosts(id))
	if err != nil {
		return err
	}
	var lines []string
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || strings.HasPrefix(f[0], "#") {
			continue
		}
		f[0] = paths.VSCodeHost(id)
		lines = append(lines, strings.Join(f, " "))
	}
	if len(lines) == 0 {
		return fmt.Errorf("no pinned key in %s", paths.KnownHosts(id))
	}
	want := strings.Join(lines, "\n") + "\n"
	if cur, err := os.ReadFile(paths.VSCodeKnownHosts(id)); err == nil && string(cur) == want {
		return nil
	}
	return os.WriteFile(paths.VSCodeKnownHosts(id), []byte(want), 0o600)
}

// mpdPubKey reads ~/.ssh/mpd_key.pub, the key mpd-virt and you reach
// every VM with. Missing, it says how to create one.
func mpdPubKey() (string, error) {
	b, err := os.ReadFile(paths.MPDKey() + ".pub")
	if os.IsNotExist(err) {
		return "", fmt.Errorf(`no %s.pub — create it:

    ssh-keygen -t rsa -b 4096 -a 100 -C mpd_key -f %s`, paths.MPDKey(), paths.MPDKey())
	}
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(b))
	if key == "" {
		return "", fmt.Errorf("%s.pub is empty", paths.MPDKey())
	}
	return key, nil
}
