// Package gw drives the gateway container (mpd-gw) that gateway/bin/start.sh
// runs: every VM's traffic goes through it over WireGuard. mpd-virt never
// builds or starts it, it only checks it is there and registers VMs with it
// through `container exec mpd-gw gw …`.
package gw

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/mutms/mpd-virt/go/internal/exec"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

// Name is the gateway container's name.
const Name = "mpd-gw"

// Network is the internal network VMs run on; gw is 10.161.254.1 there.
const Network = "mpdnet"

func gw(ctx context.Context, args ...string) (string, error) {
	r, err := exec.Capture(ctx, exec.Cmd{Name: "container", Args: append([]string{"exec", Name, "gw"}, args...)})
	if err != nil {
		return "", err
	}
	if r.Failed() {
		return "", fmt.Errorf("gw %s: %s", strings.Join(args, " "), strings.TrimSpace(r.Stderr+r.Stdout))
	}
	return strings.TrimSpace(r.Stdout), nil
}

// CheckRunning fails with the remedy when mpd-gw is not running.
func CheckRunning(ctx context.Context) error {
	r, err := exec.Capture(ctx, exec.Cmd{Name: "container", Args: []string{"ls", "-q"}})
	if err != nil {
		return err
	}
	for _, line := range strings.Split(r.Stdout, "\n") {
		if strings.TrimSpace(line) == Name {
			return nil
		}
	}
	return fmt.Errorf("the gateway container %s is not running — start it first:\n    ~/Developer/mpd-virt/gateway/bin/start.sh", Name)
}

// PubKey is gw's WireGuard public key.
func PubKey(ctx context.Context) (string, error) {
	k, err := gw(ctx, "pubkey")
	if err != nil {
		return "", err
	}
	return k, CheckKey(k)
}

// AddPeer registers (or re-keys) VM id; harmless to repeat.
func AddPeer(ctx context.Context, id vmid.ID, key string) error {
	if err := CheckKey(key); err != nil {
		return fmt.Errorf("%s WireGuard key: %w", id.Name(), err)
	}
	_, err := gw(ctx, "peer", "add", id.String(), key)
	return err
}

// RemovePeer unregisters VM id; an unknown id is not an error.
func RemovePeer(ctx context.Context, id vmid.ID) error {
	_, err := gw(ctx, "peer", "remove", id.String())
	return err
}

// Peers is the set of registered VM ids; nil when gw is not reachable.
func Peers(ctx context.Context) map[string]bool {
	out, err := gw(ctx, "peer", "list")
	if err != nil {
		return nil
	}
	return parsePeers(out)
}

// parsePeers reads `gw peer list`: one "NNN KEY" line per VM.
func parsePeers(out string) map[string]bool {
	set := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			set[f[0]] = true
		}
	}
	return set
}

// CheckKey requires exactly a WireGuard key: base64 of 32 bytes.
func CheckKey(s string) error {
	if len(s) != 44 {
		return fmt.Errorf("got %d characters, want 44", len(s))
	}
	if raw, err := base64.StdEncoding.DecodeString(s); err != nil || len(raw) != 32 {
		return fmt.Errorf("not a base64 32-byte key")
	}
	return nil
}

// What gateway/bin/start.sh creates besides mpd-gw: the container that keeps
// the mpdgw bridge alive, gw's state volume, and the networks.
var (
	extraContainers = []string{"mpd-dummy"}
	volumes         = []string{"mpd-gw-state"}
	networks        = []string{"mpdgw", Network}
)

// Delete removes the gateway: its containers, then its volume (WireGuard key
// and peers) and networks. Best-effort, each step reported; the images stay,
// so start.sh brings it back without a rebuild. Call it only once no VM is
// left on mpdnet.
func Delete(ctx context.Context) {
	steps := [][]string{
		append([]string{"delete", "--force", Name}, extraContainers...),
		append([]string{"volume", "delete"}, volumes...),
		append([]string{"network", "delete"}, networks...),
	}
	for _, args := range steps {
		label := "container " + strings.Join(args, " ")
		r, err := exec.Capture(ctx, exec.Cmd{Name: "container", Args: args})
		switch {
		case err != nil:
			fmt.Printf("  ⚠ %s: %v\n", label, err)
		case r.Failed():
			fmt.Printf("  ⚠ %s: %s\n", label, strings.TrimSpace(r.Stderr+r.Stdout))
		default:
			fmt.Printf("  ✓ %s\n", label)
		}
	}
}
