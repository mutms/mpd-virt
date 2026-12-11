// Package gw drives the gateway container (mpd-gw) that gateway/bin/start.sh
// runs: every VM's traffic goes through it over WireGuard. mpd-virt never
// builds or starts it, it only checks it is there and registers VMs with it
// through `container exec mpd-gw gw …`.
package gw

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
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
	if running(ctx, Name) {
		return nil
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

// VMState is what gw knows of one VM.
type VMState struct {
	Peer    bool // registered: its tunnel is configured
	Locked  bool // no traffic through gw either way
	Proxied bool // TCP egress through mpd-proxy
}

// Status is every VM gw knows of, by id; nil when gw is not reachable.
func Status(ctx context.Context) map[string]VMState {
	out, err := gw(ctx, "status")
	if err != nil {
		return nil
	}
	return parseStatus(out)
}

// parseStatus reads `gw status`: one "NNN [peer] [locked] [proxied]" line
// per VM.
func parseStatus(out string) map[string]VMState {
	m := map[string]VMState{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		var s VMState
		for _, w := range f[1:] {
			switch w {
			case "peer":
				s.Peer = true
			case "locked":
				s.Locked = true
			case "proxied":
				s.Proxied = true
			}
		}
		m[f[0]] = s
	}
	return m
}

// Lock cuts VM id off at gw: no traffic through the tunnel either way.
func Lock(ctx context.Context, id vmid.ID) error {
	_, err := gw(ctx, "lock", id.String())
	return err
}

// Unlock lifts a lock, whoever set it.
func Unlock(ctx context.Context, id vmid.ID) error {
	_, err := gw(ctx, "unlock", id.String())
	return err
}

// Proxy sends VM id's TCP egress through mpd-proxy.
func Proxy(ctx context.Context, id vmid.ID) error {
	_, err := gw(ctx, "proxy", id.String())
	return err
}

// Unproxy restores VM id's direct egress.
func Unproxy(ctx context.Context, id vmid.ID) error {
	_, err := gw(ctx, "unproxy", id.String())
	return err
}

// Log is VM id's event log in gw.
func Log(ctx context.Context, id vmid.ID) (string, error) {
	return gw(ctx, "log", id.String())
}

// ProxyName is the optional mitmproxy container; ProxyAddr its fixed
// address on mpdgw, where gw relays proxied VMs' connections.
const (
	ProxyName  = "mpd-proxy"
	ProxyAddr  = "10.160.254.2"
	proxyState = "mpd-proxy-state"
)

// CheckProxyRunning fails with the remedy unless mpd-proxy runs and holds
// its fixed address, the one gw relays to.
func CheckProxyRunning(ctx context.Context) error {
	hint := fmt.Errorf("%s is not running — start it first:\n    ~/Developer/mpd-virt/proxy/bin/start.sh", ProxyName)
	if !running(ctx, ProxyName) {
		return hint
	}
	r, err := exec.Capture(ctx, exec.Cmd{Name: "container", Args: []string{"exec", ProxyName, "ip", "-o", "-4", "addr", "show", "to", ProxyAddr + "/32"}})
	if err != nil {
		return err
	}
	if r.Failed() || !strings.Contains(r.Stdout, ProxyAddr+"/") {
		return fmt.Errorf("%s does not hold %s — restart it:\n    ~/Developer/mpd-virt/proxy/bin/start.sh --rebuild", ProxyName, ProxyAddr)
	}
	return nil
}

// proxyCAFile is mitmproxy's CA certificate in mpd-proxy (its key sits
// beside it and is never read).
const proxyCAFile = "/var/lib/mitm/mitmproxy-ca-cert.pem"

// ProxyCA is mitmproxy's CA certificate, re-encoded from the one parsed
// certificate: mpd-proxy is not trusted, so nothing but exactly one CA
// certificate passes into a VM's trust store.
func ProxyCA(ctx context.Context) ([]byte, error) {
	r, err := exec.Capture(ctx, exec.Cmd{Name: "container", Args: []string{"exec", ProxyName, "cat", proxyCAFile}})
	if err != nil {
		return nil, err
	}
	if r.Failed() {
		return nil, fmt.Errorf("reading %s's CA: %s", ProxyName, strings.TrimSpace(r.Stderr+r.Stdout))
	}
	return CheckCACert([]byte(r.Stdout))
}

// CheckCACert accepts exactly one PEM CERTIFICATE block (nothing else in the
// input) holding a CA certificate, and returns it re-encoded.
func CheckCACert(in []byte) ([]byte, error) {
	block, rest := pem.Decode(in)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("not a PEM certificate")
	}
	if strings.TrimSpace(string(rest)) != "" {
		return nil, fmt.Errorf("more than one PEM block")
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, err
	}
	if !c.IsCA || !c.BasicConstraintsValid {
		return nil, fmt.Errorf("not a CA certificate")
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw}), nil
}

// running reports whether container name is running.
func running(ctx context.Context, name string) bool {
	r, err := exec.Capture(ctx, exec.Cmd{Name: "container", Args: []string{"ls", "-q"}})
	if err != nil {
		return false
	}
	for _, line := range strings.Split(r.Stdout, "\n") {
		if strings.TrimSpace(line) == name {
			return true
		}
	}
	return false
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

// Delete removes the gateway: its containers (mpd-proxy too, when it
// exists), then its volumes (WireGuard key, peers, logs) and networks. Best-effort, each step reported; the images stay,
// so start.sh brings it back without a rebuild. Call it only once no VM is
// left on mpdnet.
func Delete(ctx context.Context) {
	steps := [][]string{
		append([]string{"delete", "--force", Name}, extraContainers...),
		append([]string{"volume", "delete"}, volumes...),
	}
	// mpd-proxy is optional: delete it only when it is there.
	if r, err := exec.Capture(ctx, exec.Cmd{Name: "container", Args: []string{"inspect", ProxyName}}); err == nil && !r.Failed() && strings.Contains(r.Stdout, ProxyName) {
		steps = append(steps, []string{"delete", "--force", ProxyName})
	}
	if r, err := exec.Capture(ctx, exec.Cmd{Name: "container", Args: []string{"volume", "inspect", proxyState}}); err == nil && !r.Failed() {
		steps = append(steps, []string{"volume", "delete", proxyState})
	}
	steps = append(steps, append([]string{"network", "delete"}, networks...))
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
