// Package servers keeps names under mpd.test for machines that are not mpd
// VMs — a git server on the home LAN, say. The Mac sends every *.mpd.test
// query to gw, so gw is the only place such a name can be answered. Each
// name is a file on gw's state volume holding its IPv4 address; dnsmasq
// serves them from a hosts file it re-reads on SIGHUP. Names only: reaching
// the address is the ordinary forward rule, the same as the internet.
package servers

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

const (
	Dir        = "/var/lib/gw/servers"
	HostsFile  = "/run/gw/servers.hosts"
	DnsmasqPID = "/run/gw/dnsmasq.pid"
)

// Server is one named machine.
type Server struct {
	Name string
	IP   string
}

// A name is <label>[.<label>…].mpd.test, lower case.
var validName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+mpd\.test$`)

// vmZone matches a VM's zone and anything under it: those are the VM's own.
var vmZone = regexp.MustCompile(`(^|\.)[0-9]{3}\.mpd\.test$`)

// CheckName accepts a name under mpd.test that no VM owns.
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("invalid name %q: want <name>.mpd.test", name)
	}
	if vmZone.MatchString(name) {
		return fmt.Errorf("%q is inside a VM's zone <NNN>.mpd.test", name)
	}
	return nil
}

// CheckIP accepts a literal IPv4 address.
func CheckIP(ip string) error {
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is4() {
		return fmt.Errorf("invalid IPv4 address %q", ip)
	}
	return nil
}

// List reads the servers, sorted by name.
func List() ([]Server, error) {
	ents, err := os.ReadDir(Dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Server
	for _, e := range ents {
		if CheckName(e.Name()) != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(Dir, e.Name()))
		if err != nil {
			return nil, err
		}
		ip := strings.TrimSpace(string(b))
		if CheckIP(ip) != nil {
			continue
		}
		out = append(out, Server{Name: e.Name(), IP: ip})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Add records (or re-addresses) a server and applies it.
func Add(name, ip string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	if err := CheckIP(ip); err != nil {
		return err
	}
	if err := os.MkdirAll(Dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(Dir, name), []byte(ip+"\n"), 0o600); err != nil {
		return err
	}
	return Apply()
}

// Remove forgets a server. Removing an unknown name is not an error.
func Remove(name string) error {
	if err := CheckName(name); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(Dir, name)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return Apply()
}

// Apply rewrites dnsmasq's hosts file and has dnsmasq re-read it.
func Apply() error {
	ss, err := List()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(HostsFile), 0o755); err != nil {
		return err
	}
	tmp := HostsFile + ".new"
	if err := os.WriteFile(tmp, []byte(render(ss)), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, HostsFile); err != nil {
		return err
	}
	if pid, err := os.ReadFile(DnsmasqPID); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(pid))); err == nil {
			_ = syscall.Kill(n, syscall.SIGHUP)
		}
	}
	return nil
}

func render(ss []Server) string {
	var b strings.Builder
	for _, s := range ss {
		fmt.Fprintf(&b, "%s %s\n", s.IP, s.Name)
	}
	return b.String()
}
