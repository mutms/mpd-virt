// Package mgmt guards the address reserved for future gateway management,
// which VMs must never reach. gw-init's ruleset blocks every attempt in the
// kernel and locks the sending address at once; this package locks the
// whole VM and logs the attempt. HTTP attempts are redirected to a listener here so the request
// can be logged; it never answers.
package mgmt

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/mutms/mpd-virt/gateway/go/internal/vmlog"
	"github.com/mutms/mpd-virt/gateway/go/internal/vmstate"
)

// HTTPListen is where gw-init redirects TCP 80 for the reserved address:
// gw's own tunnel address, which is what nft's redirect targets on wg0.
const HTTPListen = "10.162.0.1:9080"

const (
	readLimit   = 4096
	readTimeout = 2 * time.Second
	maxConns    = 64
	pollEvery   = time.Second
)

// Serve runs the HTTP listener and the hit poller until ctx ends.
func Serve(ctx context.Context) {
	go poll(ctx)
	ln, err := net.Listen("tcp4", HTTPListen)
	if err != nil {
		log.Printf("gw: mgmt: %v", err)
		return
	}
	go func() { <-ctx.Done(); ln.Close() }()
	sem := make(chan struct{}, maxConns)
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		select {
		case sem <- struct{}{}:
			go func() {
				defer func() { <-sem }()
				handle(c)
			}()
		default:
			c.Close()
		}
	}
}

func handle(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(readTimeout))
	req := readRequest(io.LimitReader(c, readLimit))
	src, err := netip.ParseAddrPort(c.RemoteAddr().String())
	if err != nil {
		return
	}
	block(src.Addr(), "tcp/80 "+req)
}

// readRequest returns "METHOD host/target" from the head of an HTTP
// request, or a placeholder when the VM sent nothing usable in time.
func readRequest(r io.Reader) string {
	br := bufio.NewReader(r)
	line, err := br.ReadString('\n')
	f := strings.Fields(line)
	if len(f) < 2 {
		if err != nil && line == "" {
			return "(no request)"
		}
		return "(not http) " + strings.TrimSpace(line)
	}
	method, target := f[0], f[1]
	host := ""
	for {
		h, err := br.ReadString('\n')
		h = strings.TrimRight(h, "\r\n")
		if k, v, ok := strings.Cut(h, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "host") {
			host = strings.TrimSpace(v)
		}
		if err != nil || h == "" {
			break
		}
	}
	return method + " " + host + target
}

// block locks the VM that addr belongs to, with what it tried.
func block(addr netip.Addr, what string) {
	id, ok := vmlog.IDFromAddr(addr)
	if !ok {
		log.Printf("gw: mgmt: %s from %s (no VM)", vmlog.Clean(what), addr)
		return
	}
	if err := vmstate.Lock(id, fmt.Sprintf("mgmt %s from %s", what, addr)); err != nil {
		log.Printf("gw: mgmt: locking %s: %v", id, err)
	}
}

// poll picks up the attempts the kernel recorded (everything but TCP 80),
// locks their VMs and clears the entries.
func poll(ctx context.Context) {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		for _, name := range []string{"hits", "hits_other"} {
			elems, err := vmstate.Elements(name)
			if err != nil {
				continue
			}
			for _, e := range elems {
				if a, err := netip.ParseAddr(e[0]); err == nil {
					block(a, describe(e))
				}
				_ = vmstate.DeleteElement(name, e)
			}
		}
	}
}

// describe renders a hit (address, protocol[, port]) as "tcp/22" or "icmp".
func describe(e []string) string {
	switch len(e) {
	case 3:
		return proto(e[1]) + "/" + e[2]
	case 2:
		return proto(e[1])
	}
	return "?"
}

// proto names the protocols nft may print as numbers.
func proto(p string) string {
	switch p {
	case "1":
		return "icmp"
	case "6":
		return "tcp"
	case "17":
		return "udp"
	}
	return p
}
