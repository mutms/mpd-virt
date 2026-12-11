// Package vmlog keeps one event log per VM on gw's state volume:
// registration, lock and proxy changes, blocked access to the reserved
// address. Lines carry strings a VM chose (a request line, say), so every
// line is reduced to printable ASCII and capped before it is written.
package vmlog

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Dir holds NNN.log and its one rotated copy NNN.log.1.
var Dir = "/var/lib/gw/log"

const (
	maxLine = 1024
	maxSize = 1 << 20
)

func path(id string) string { return filepath.Join(Dir, id+".log") }

// Append writes one timestamped line to VM id's log, rotating it once it
// passes maxSize. Errors are returned, never fatal to the caller's action.
func Append(id, format string, args ...any) error {
	if err := os.MkdirAll(Dir, 0o700); err != nil {
		return err
	}
	p := path(id)
	if fi, err := os.Stat(p); err == nil && fi.Size() > maxSize {
		_ = os.Rename(p, p+".1")
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	line := time.Now().UTC().Format(time.RFC3339) + " " + Clean(fmt.Sprintf(format, args...))
	_, err = f.WriteString(line + "\n")
	return err
}

// Read returns VM id's log, the rotated copy first; empty when there is none.
func Read(id string) (string, error) {
	var b strings.Builder
	for _, p := range []string{path(id) + ".1", path(id)} {
		data, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		b.Write(data)
	}
	return b.String(), nil
}

// Clean maps every byte outside printable ASCII to '?' and caps the length,
// so nothing a VM sends can forge a line or reach a terminal as an escape.
func Clean(s string) string {
	cut := len(s) > maxLine
	if cut {
		s = s[:maxLine]
	}
	b := []byte(s)
	for i, c := range b {
		if c < 0x20 || c > 0x7e {
			b[i] = '?'
		}
	}
	if cut {
		b = append(b, "..."...)
	}
	return string(b)
}

// IDFromAddr maps a VM-side address to its id: 10.162.0.NNN (the tunnel)
// or 10.163.NNN.x (its container subnet). ok is false for anything else.
func IDFromAddr(a netip.Addr) (id string, ok bool) {
	if !a.Is4() {
		a = a.Unmap()
		if !a.Is4() {
			return "", false
		}
	}
	b := a.As4()
	var n byte
	switch {
	case b[0] == 10 && b[1] == 162 && b[2] == 0:
		n = b[3]
	case b[0] == 10 && b[1] == 163:
		n = b[2]
	default:
		return "", false
	}
	if n < 100 || n > 254 {
		return "", false
	}
	return fmt.Sprintf("%d", n), true
}
