// Package banned locks VMs that reach for the names and addresses in
// /etc/gw/banned: channels stolen data leaves by (messaging bots,
// webhooks, tunnels, paste sites, DNS loggers). gw-init has dnsmasq answer
// the names with NXDOMAIN and the kernel drop the addresses, recording
// each attempt; this package locks the VM and logs what it tried.
package banned

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/mutms/mpd-virt/gateway/go/internal/vmlog"
	"github.com/mutms/mpd-virt/gateway/go/internal/vmstate"
)

// File is the list, one name or IPv4 range per line, # comments.
const File = "/etc/gw/banned"

const pollEvery = time.Second

// List is the banned names (each covers its subdomains).
type List struct {
	names map[string]bool
}

// Load reads the names from path; address ranges are the kernel's.
func Load(path string) (*List, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parse(bufio.NewScanner(f))
}

func parse(sc *bufio.Scanner) (*List, error) {
	l := &List{names: map[string]bool{}}
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		e := strings.ToLower(strings.TrimSuffix(f[0], "."))
		if strings.Trim(e, "0123456789./") == "" {
			continue // an address range
		}
		l.names[e] = true
	}
	return l, sc.Err()
}

// Match is the entry that bans name (the name or a parent domain), or "".
func (l *List) Match(name string) string {
	if l == nil {
		return ""
	}
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	for n := name; n != ""; {
		if l.names[n] {
			return n
		}
		_, rest, ok := strings.Cut(n, ".")
		if !ok {
			break
		}
		n = rest
	}
	return ""
}

// Query locks VM id when name is banned: called for each DNS question a
// VM asks gw (dnsnames).
func (l *List) Query(id, name string) {
	if m := l.Match(name); m != "" {
		lock(id, fmt.Sprintf("banned name %s", name))
	}
}

// Serve picks up the kernel's records of packets to banned addresses
// until ctx ends, locks their VMs and clears the entries.
func Serve(ctx context.Context) {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		elems, err := vmstate.Elements("banned_hits")
		if err != nil {
			continue
		}
		for _, e := range elems {
			if len(e) == 2 {
				if a, err := netip.ParseAddr(e[0]); err == nil {
					if id, ok := vmlog.IDFromAddr(a); ok {
						lock(id, fmt.Sprintf("banned address %s from %s", vmlog.Clean(e[1]), a))
					}
				}
			}
			_ = vmstate.DeleteElement("banned_hits", e)
		}
	}
}

func lock(id, reason string) {
	if err := vmstate.Lock(id, reason); err != nil {
		log.Printf("gw: banned: locking %s: %v", id, err)
	}
}
