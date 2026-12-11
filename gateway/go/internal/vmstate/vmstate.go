// Package vmstate keeps the per-VM switches gw enforces: locked (no tunnel
// traffic either way) and proxied (TCP egress through mpd-proxy). Each is a
// file per VM on gw's state volume, mirrored into an nft set that
// gw-init's static ruleset matches on. A restart loses the sets but not the
// files, so ApplyAll runs on every start.
package vmstate

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/mutms/mpd-virt/gateway/go/internal/peers"
	"github.com/mutms/mpd-virt/gateway/go/internal/vmlog"
)

// Root holds the locked/ and proxied/ flag directories.
var Root = "/var/lib/gw"

// The two switches, each named after its directory and its nft set.
const (
	Locked  = "locked"
	Proxied = "proxied"
)

// MgmtAddr is reserved for future gateway management: off-limits to VMs.
const MgmtAddr = "10.160.254.3"

func flag(kind, id string) string { return filepath.Join(Root, kind, id) }

// Is reports whether VM id has switch kind on.
func Is(kind, id string) bool {
	_, err := os.Stat(flag(kind, id))
	return err == nil
}

// IDs lists the VMs with switch kind on, sorted.
func IDs(kind string) []string {
	ents, _ := os.ReadDir(filepath.Join(Root, kind))
	var out []string
	for _, e := range ents {
		if peers.CheckID(e.Name()) == nil {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// Lock cuts VM id off; reason goes to its log. Locking a locked VM only
// logs the reason.
func Lock(id, reason string) error {
	if err := peers.CheckID(id); err != nil {
		return err
	}
	was := Is(Locked, id)
	if err := set(Locked, id, true, reason); err != nil {
		return err
	}
	if was {
		return vmlog.Append(id, "blocked (already locked): %s", reason)
	}
	return vmlog.Append(id, "locked: %s", reason)
}

// Unlock restores VM id's traffic, including the addresses the kernel
// locked on its own.
func Unlock(id string) error {
	if err := peers.CheckID(id); err != nil {
		return err
	}
	if err := set(Locked, id, false, ""); err != nil {
		return err
	}
	forgetDynamic(id)
	return vmlog.Append(id, "unlocked")
}

// Proxy sends VM id's TCP egress through mpd-proxy (and drops its UDP).
func Proxy(id string) error {
	if err := peers.CheckID(id); err != nil {
		return err
	}
	if err := set(Proxied, id, true, ""); err != nil {
		return err
	}
	return vmlog.Append(id, "proxied")
}

// Unproxy restores VM id's direct egress.
func Unproxy(id string) error {
	if err := peers.CheckID(id); err != nil {
		return err
	}
	if err := set(Proxied, id, false, ""); err != nil {
		return err
	}
	return vmlog.Append(id, "unproxied")
}

// Clear drops both switches without logging: for `peer remove`, so a VM
// created again at the same number starts clean. The log is kept.
func Clear(id string) error {
	if err := peers.CheckID(id); err != nil {
		return err
	}
	for _, kind := range []string{Locked, Proxied} {
		if err := set(kind, id, false, ""); err != nil {
			return err
		}
	}
	forgetDynamic(id)
	return nil
}

func set(kind, id string, on bool, content string) error {
	p := flag(kind, id)
	if on {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(vmlog.Clean(content)+"\n"), 0o600); err != nil {
			return err
		}
	} else if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return sync(kind)
}

// ApplyAll loads both sets from the flag files; run once at gw start.
func ApplyAll() error {
	for _, kind := range []string{Locked, Proxied} {
		if err := sync(kind); err != nil {
			return err
		}
	}
	return nil
}

// sync replaces set kind's elements with the flagged VMs' addresses, in
// one nft transaction.
func sync(kind string) error {
	return nftScript(syncScript(kind, IDs(kind)))
}

func syncScript(kind string, ids []string) string {
	s := "flush set inet gw " + kind + "\n"
	if len(ids) > 0 {
		var elems []string
		for _, id := range ids {
			elems = append(elems, peers.TunnelIP(id), peers.Subnet(id))
		}
		s += "add element inet gw " + kind + " { " + strings.Join(elems, ", ") + " }\n"
	}
	return s
}

// forgetDynamic removes VM id's sources from locked_src and its pending
// entries from the hit sets, so an unlock is complete and not undone by
// the next poll.
func forgetDynamic(id string) {
	for _, name := range []string{"locked_src", "hits", "hits_other"} {
		elems, err := Elements(name)
		if err != nil {
			continue
		}
		for _, e := range elems {
			if got, ok := ElemID(e); ok && got == id {
				_ = DeleteElement(name, e)
			}
		}
	}
}

// Elements lists set name's elements, each as its parts: one for a plain
// address, three (address, protocol, port) or two for the hit sets.
func Elements(name string) ([][]string, error) {
	out, err := exec.Command("nft", "-j", "list", "set", "inet", "gw", name).Output()
	if err != nil {
		return nil, fmt.Errorf("nft list set %s: %v", name, err)
	}
	return parseElements(out)
}

// ElemID maps an element's address to the VM it belongs to.
func ElemID(e []string) (string, bool) {
	if len(e) == 0 {
		return "", false
	}
	a, err := netip.ParseAddr(e[0])
	if err != nil {
		return "", false
	}
	return vmlog.IDFromAddr(a)
}

// DeleteElement removes one element; it fails when the element is gone.
func DeleteElement(name string, e []string) error {
	return nftScript("delete element inet gw " + name + " { " + strings.Join(e, " . ") + " }\n")
}

func parseElements(data []byte) ([][]string, error) {
	var doc struct {
		Nftables []struct {
			Set *struct {
				Elem []any `json:"elem"`
			} `json:"set"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	var out [][]string
	for _, item := range doc.Nftables {
		if item.Set == nil {
			continue
		}
		for _, e := range item.Set.Elem {
			if parts := elemParts(e); len(parts) > 0 {
				out = append(out, parts)
			}
		}
	}
	return out, nil
}

// elemParts flattens nft's JSON for one element: a bare value, a
// {"concat": [...]}, or either wrapped in {"elem": {"val": ...}} when the
// set has timeouts.
func elemParts(v any) []string {
	switch t := v.(type) {
	case string:
		return []string{t}
	case float64:
		return []string{strconv.Itoa(int(t))}
	case map[string]any:
		if e, ok := t["elem"].(map[string]any); ok {
			return elemParts(e["val"])
		}
		if c, ok := t["concat"].([]any); ok {
			var parts []string
			for _, p := range c {
				parts = append(parts, elemParts(p)...)
			}
			return parts
		}
	}
	return nil
}

func nftScript(script string) error {
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("nft: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
