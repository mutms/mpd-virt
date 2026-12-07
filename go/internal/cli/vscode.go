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

// setupVSCode readies `ssh vscode.vm.<NNN>.mpd.test` for a VM: the host-key
// pin under that name and, with ~/.ssh/mpd_key, its agent. Best-effort: a
// failure warns and never fails a verb. Runs after first contact.
func setupVSCode(ctx context.Context, id vmid.ID) {
	if err := pinVSCodeHost(id); err != nil {
		fmt.Printf("  ⚠ VS Code host key pin: %v\n", err)
	}
	if mpdPubKey() == "" {
		return
	}
	if err := ensureMPDAgent(ctx); err != nil {
		fmt.Printf("  ⚠ mpd_key agent: %v\n", err)
	}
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

// mpdPubKey is ~/.ssh/mpd_key.pub, or "" when you have none.
func mpdPubKey() string {
	b, err := os.ReadFile(paths.MPDKey() + ".pub")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
