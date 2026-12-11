// Package relay carries a proxied VM's TCP to mpd-proxy. gw-init's ruleset
// redirects the VM's outgoing TCP here; the relay recovers the original
// destination, asks mpd-proxy for it with an explicit CONNECT, and copies
// both ways. mpd-proxy only ever sees CONNECT requests from gw: it has no
// path to the tunnel, the VMs or gw's state. If it is down, the VM's
// connections fail: never direct.
package relay

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mutms/mpd-virt/gateway/go/internal/vmlog"
)

const (
	// Listen is gw's tunnel address, the target of nft's redirect on wg0.
	Listen = "10.162.0.1:9002"
	// Proxy is mpd-proxy's fixed address on mpdgw and its proxy port.
	Proxy = "10.160.254.2:8080"

	maxConns       = 2048
	dialTimeout    = 5 * time.Second
	connectTimeout = 10 * time.Second
	idleTimeout    = 10 * time.Minute
	headLimit      = 4096
)

// internal is everything a VM may never reach through gw: mpdgw, mpdnet,
// the tunnel and the VM subnets.
var (
	internal  = netip.MustParsePrefix("10.160.0.0/14")
	broadcast = netip.MustParseAddr("255.255.255.255")
)

// Names tells the relay what a VM called an address; nil names nothing.
type Names interface {
	Lookup(id string, ip netip.Addr) string
}

// Serve accepts redirected connections until ctx ends.
func Serve(ctx context.Context, names Names) {
	ln, err := net.Listen("tcp4", Listen)
	if err != nil {
		log.Printf("gw: relay: %v", err)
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
				handle(c.(*net.TCPConn), names)
			}()
		default:
			c.Close()
		}
	}
}

func handle(c *net.TCPConn, names Names) {
	defer c.Close()
	dst, err := originalDst(c)
	if err != nil || !Allowed(dst.Addr()) {
		return
	}
	up, br, err := connect(Proxy, dst, labels(c, dst, names))
	if err != nil {
		return
	}
	defer up.Close()
	splice(c, up, br)
}

// Allowed refuses what the forward rules would drop anyway: gw's own
// networks, and anything that is not a plain IPv4 unicast address.
func Allowed(a netip.Addr) bool {
	return a.Is4() && !internal.Contains(a) && !a.IsLoopback() && !a.IsUnspecified() &&
		!a.IsMulticast() && !a.IsLinkLocalUnicast() && a != broadcast
}

// labels are the CONNECT headers that tell mpd-proxy where a connection
// came from: X-Mpd-VM is the VM's name, X-Mpd-Src its address and port (the
// tunnel or a podman container), X-Mpd-Name the name the VM resolved to the
// destination through gw, when there is one.
func labels(c net.Conn, dst netip.AddrPort, names Names) map[string]string {
	src, err := netip.ParseAddrPort(c.RemoteAddr().String())
	if err != nil {
		return nil
	}
	id, ok := vmlog.IDFromAddr(src.Addr())
	if !ok {
		return nil
	}
	h := map[string]string{"X-Mpd-VM": "mpd-" + id, "X-Mpd-Src": src.String()}
	if names != nil {
		if n := names.Lookup(id, dst.Addr()); n != "" {
			h["X-Mpd-Name"] = n
		}
	}
	return h
}

// connect opens a tunnel to dst through the proxy at addr. The reader it
// returns holds any bytes the proxy sent past its response head.
func connect(addr string, dst netip.AddrPort, headers map[string]string) (net.Conn, *bufio.Reader, error) {
	up, err := net.DialTimeout("tcp4", addr, dialTimeout)
	if err != nil {
		return nil, nil, err
	}
	br, err := handshake(up, dst, headers)
	if err != nil {
		up.Close()
		return nil, nil, err
	}
	return up, br, nil
}

// handshake sends CONNECT for dst and reads the proxy's response head,
// bounded in size and time.
func handshake(up net.Conn, dst netip.AddrPort, headers map[string]string) (*bufio.Reader, error) {
	_ = up.SetDeadline(time.Now().Add(connectTimeout))
	defer up.SetDeadline(time.Time{})
	var req strings.Builder
	fmt.Fprintf(&req, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", dst, dst)
	for _, k := range []string{"X-Mpd-VM", "X-Mpd-Src", "X-Mpd-Name"} {
		if v := headers[k]; v != "" {
			fmt.Fprintf(&req, "%s: %s\r\n", k, v)
		}
	}
	req.WriteString("\r\n")
	if _, err := io.WriteString(up, req.String()); err != nil {
		return nil, err
	}
	br := bufio.NewReaderSize(up, headLimit)
	status, err := br.ReadString('\n')
	if err != nil {
		return nil, err
	}
	f := strings.Fields(status)
	if len(f) < 2 || !strings.HasPrefix(f[0], "HTTP/1.") || f[1] != "200" {
		return nil, errors.New("proxy refused")
	}
	for n := len(status); ; {
		line, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		if n += len(line); n > headLimit {
			return nil, errors.New("proxy response head too large")
		}
		if strings.TrimRight(line, "\r\n") == "" {
			return br, nil
		}
	}
}

// splice copies both ways until either side ends or goes idle.
func splice(down net.Conn, up net.Conn, upr io.Reader) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); copyIdle(up, down, down); closeWrite(up) }()
	go func() { defer wg.Done(); copyIdle(down, upr, up); closeWrite(down) }()
	wg.Wait()
}

// copyIdle copies src to dst, giving up when nothing arrives on conn
// (src's connection) for idleTimeout.
func copyIdle(dst io.Writer, src io.Reader, conn net.Conn) {
	buf := make([]byte, 32<<10)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(idleTimeout))
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func closeWrite(c net.Conn) {
	if t, ok := c.(*net.TCPConn); ok {
		_ = t.CloseWrite()
	}
}

// originalDst reads the destination the VM dialled before nft redirected
// it (SO_ORIGINAL_DST, which returns a sockaddr_in; the IPv6Mreq getter
// is the stdlib's way to read those bytes).
func originalDst(c *net.TCPConn) (netip.AddrPort, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return netip.AddrPort{}, err
	}
	var dst netip.AddrPort
	var serr error
	err = raw.Control(func(fd uintptr) {
		const soOriginalDst = 80
		m, err := syscall.GetsockoptIPv6Mreq(int(fd), syscall.IPPROTO_IP, soOriginalDst)
		if err != nil {
			serr = err
			return
		}
		b := m.Multiaddr
		port := uint16(b[2])<<8 | uint16(b[3])
		dst = netip.AddrPortFrom(netip.AddrFrom4([4]byte{b[4], b[5], b[6], b[7]}), port)
	})
	if err != nil {
		return netip.AddrPort{}, err
	}
	return dst, serr
}
