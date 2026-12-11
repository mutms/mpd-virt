// Package dnsnames remembers which name each VM resolved to which address,
// from gw's dnsmasq query log, so the relay can tell mpd-proxy that
// 140.82.121.4:22 is github.com. The names come from gw's own DNS answers:
// a VM can only choose what it asks, not what the answer maps to.
package dnsnames

import (
	"bufio"
	"context"
	"io"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/mutms/mpd-virt/gateway/go/internal/vmlog"
)

// LogFile is where gw-init points dnsmasq's --log-facility.
const LogFile = "/run/gw/dnsmasq.log"

const (
	keep      = 24 * time.Hour // VMs cache answers in their own dnsmasq
	maxNames  = 100000
	maxLog    = 8 << 20 // truncated past this; dnsmasq appends (O_APPEND)
	pollEvery = 500 * time.Millisecond
)

type key struct {
	id string
	ip netip.Addr
}

type entry struct {
	name string
	seen time.Time
}

// Map is VM id + address → the name the VM last resolved to it.
type Map struct {
	mu    sync.Mutex
	names map[key]entry

	// OnQuery, when set before Follow, is told each name a VM asks for.
	OnQuery func(id, name string)

	// queries maps a dnsmasq serial to the name asked, so a CNAME chain's
	// final address is labelled with the name the VM asked for.
	queries map[string]string

	// The log being followed: a lookup that misses reads it first, since
	// a VM connects within milliseconds of the answer.
	logMu   sync.Mutex
	path    string
	off     int64
	partial string
}

// New returns an empty map that reads path when following.
func New(path string) *Map {
	return &Map{names: map[key]entry{}, queries: map[string]string{}, path: path}
}

// Lookup is the name VM id resolved to ip, or "".
func (m *Map) Lookup(id string, ip netip.Addr) string {
	if n := m.lookup(id, ip); n != "" {
		return n
	}
	m.catchUp()
	return m.lookup(id, ip)
}

func (m *Map) lookup(id string, ip netip.Addr) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.names[key{id, ip}]
	if !ok || time.Since(e.seen) > keep {
		return ""
	}
	return e.name
}

// validName is what a DNS name looks like once dnsmasq has logged it.
var validName = regexp.MustCompile(`^[A-Za-z0-9_]([A-Za-z0-9_.-]{0,251}[A-Za-z0-9_.])?$`)

// Add reads one dnsmasq --log-queries=extra line, e.g.
//
//	Dec 11 10:34:25 dnsmasq[12]: 2 10.162.0.141/34991 query[A] example.com from 10.162.0.141
//	Dec 11 10:34:25 dnsmasq[12]: 2 10.162.0.141/34991 reply example.com is 104.20.23.154
func (m *Map) Add(line string) {
	_, rest, ok := strings.Cut(line, "]: ")
	if !ok {
		return
	}
	f := strings.Fields(rest)
	if len(f) < 4 {
		return
	}
	serial, client, verb, name := f[0], f[1], f[2], strings.ToLower(f[3])
	clientAddr, _, _ := strings.Cut(client, "/")
	addr, err := netip.ParseAddr(clientAddr)
	if err != nil {
		return
	}
	id, ok := vmlog.IDFromAddr(addr)
	if !ok || !validName.MatchString(name) {
		return
	}
	if strings.HasPrefix(verb, "query[") && m.OnQuery != nil {
		m.OnQuery(id, name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case strings.HasPrefix(verb, "query["):
		if len(m.queries) > 10000 {
			m.queries = map[string]string{}
		}
		m.queries[serial] = name
	case verb == "reply" || verb == "cached":
		if len(f) < 6 || f[4] != "is" {
			return
		}
		ip, err := netip.ParseAddr(f[5])
		if err != nil || !ip.Is4() {
			return
		}
		asked := m.queries[serial]
		if asked == "" {
			asked = name
		}
		if len(m.names) >= maxNames {
			m.sweep()
		}
		m.names[key{id, ip}] = entry{asked, time.Now()}
	}
}

// sweep drops expired names, and everything if that is not enough.
func (m *Map) sweep() {
	for k, e := range m.names {
		if time.Since(e.seen) > keep {
			delete(m.names, k)
		}
	}
	if len(m.names) >= maxNames {
		m.names = map[key]entry{}
	}
}

// Follow reads the log as dnsmasq appends to it until ctx ends.
func (m *Map) Follow(ctx context.Context) {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		m.catchUp()
	}
}

// catchUp reads what dnsmasq appended since the last read, truncating the
// log when it grows past maxLog.
func (m *Map) catchUp() {
	m.logMu.Lock()
	defer m.logMu.Unlock()
	fi, err := os.Stat(m.path)
	if err != nil {
		return
	}
	if fi.Size() < m.off {
		m.off, m.partial = 0, ""
	}
	if fi.Size() > m.off {
		m.off, m.partial = m.read(m.path, m.off, m.partial)
	}
	if m.off > maxLog {
		_ = os.Truncate(m.path, 0)
		m.off, m.partial = 0, ""
	}
}

func (m *Map) read(path string, off int64, partial string) (int64, string) {
	f, err := os.Open(path)
	if err != nil {
		return off, partial
	}
	defer f.Close()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return off, partial
	}
	br := bufio.NewReader(f)
	for {
		s, err := br.ReadString('\n')
		off += int64(len(s))
		if err != nil {
			return off, partial + s
		}
		m.Add(partial + strings.TrimSuffix(s, "\n"))
		partial = ""
	}
}
