// Package peers keeps gw's WireGuard peers: one per mpd VM, keyed by the
// VM's three-digit id NNN. The list lives on gw's state volume, one file per
// VM holding its public key, and is applied to wg0, the routing table and
// dnsmasq's per-zone servers. A restart loses everything but the files, so
// ApplyAll runs on every start.
package peers

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

const (
	Dir         = "/var/lib/gw/peers"
	ServersFile = "/run/gw/dnsmasq-servers"
	DnsmasqPID  = "/run/gw/dnsmasq.pid"
)

// Peer is one registered VM.
type Peer struct {
	ID  string
	Key string
}

// CheckID accepts the plain ids 100-254, always three digits.
func CheckID(id string) error {
	n, err := strconv.Atoi(id)
	if err != nil || len(id) != 3 || n < 100 || n > 254 {
		return fmt.Errorf("invalid VM id %q: want 100-254", id)
	}
	return nil
}

// CheckKey accepts a WireGuard public key: 32 bytes, base64.
func CheckKey(key string) error {
	b, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(b) != 32 {
		return fmt.Errorf("invalid WireGuard public key %q", key)
	}
	return nil
}

// TunnelIP is VM id's tunnel address as a /32.
func TunnelIP(id string) string { return "10.162.0." + id + "/32" }

// Subnet is VM id's container subnet.
func Subnet(id string) string { return "10.163." + id + ".0/24" }

// List reads the registered peers, sorted by id.
func List() ([]Peer, error) {
	ents, err := os.ReadDir(Dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Peer
	for _, e := range ents {
		if CheckID(e.Name()) != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(Dir, e.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, Peer{ID: e.Name(), Key: strings.TrimSpace(string(b))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Add registers (or re-keys) VM id and applies it.
func Add(id, key string) error {
	if err := CheckID(id); err != nil {
		return err
	}
	if err := CheckKey(key); err != nil {
		return err
	}
	if old, err := os.ReadFile(filepath.Join(Dir, id)); err == nil {
		if k := strings.TrimSpace(string(old)); k != key {
			_ = run("wg", "set", "wg0", "peer", k, "remove")
		}
	}
	if err := os.MkdirAll(Dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(Dir, id), []byte(key+"\n"), 0o600); err != nil {
		return err
	}
	if err := apply(Peer{ID: id, Key: key}); err != nil {
		return err
	}
	return writeServers()
}

// Remove unregisters VM id. Removing an unknown id is not an error.
func Remove(id string) error {
	if err := CheckID(id); err != nil {
		return err
	}
	path := filepath.Join(Dir, id)
	if old, err := os.ReadFile(path); err == nil {
		_ = run("wg", "set", "wg0", "peer", strings.TrimSpace(string(old)), "remove")
	}
	_ = run("ip", "route", "del", Subnet(id), "dev", "wg0")
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return writeServers()
}

// ApplyAll applies every registered peer; run once at gw start.
func ApplyAll() error {
	ps, err := List()
	if err != nil {
		return err
	}
	for _, p := range ps {
		if err := apply(p); err != nil {
			return err
		}
	}
	return writeServers()
}

// apply puts one peer on wg0 and routes its container subnet into the tunnel.
// No endpoint: the VM dials in, and its keepalive keeps the path open.
func apply(p Peer) error {
	if err := run("wg", "set", "wg0", "peer", p.Key, "allowed-ips", TunnelIP(p.ID)+","+Subnet(p.ID)); err != nil {
		return err
	}
	return run("ip", "route", "replace", Subnet(p.ID), "dev", "wg0")
}

// writeServers sends each VM's zone <NNN>.mpd.test to the VM's own dnsmasq
// and tells gw's dnsmasq to re-read the file.
func writeServers() error {
	ps, err := List()
	if err != nil {
		return err
	}
	var b strings.Builder
	for _, p := range ps {
		fmt.Fprintf(&b, "server=/%s.mpd.test/10.163.%s.1\n", p.ID, p.ID)
	}
	if err := os.MkdirAll(filepath.Dir(ServersFile), 0o755); err != nil {
		return err
	}
	tmp := ServersFile + ".new"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, ServersFile); err != nil {
		return err
	}
	if pid, err := os.ReadFile(DnsmasqPID); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(pid))); err == nil {
			_ = syscall.Kill(n, syscall.SIGHUP)
		}
	}
	return nil
}

func run(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
