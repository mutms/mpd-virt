package cli

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"regexp"

	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/mutms/mpd-virt/go/internal/host"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

// proxyCAPath is where a proxied VM trusts mitmproxy's CA: the system store,
// which apt, curl, git, PHP and Go read. Only while the VM is proxied.
const proxyCAPath = "/usr/local/share/ca-certificates/mpd-proxy.crt"

// syncProxyCA makes the VM's trust in mitmproxy's CA follow its proxy
// switch: present while proxied, gone otherwise. Best-effort, like the
// other pushes: a failure warns with the remedy and never fails the verb.
func syncProxyCA(ctx context.Context, t host.Target, idPad string, proxied bool) {
	if err := setProxyCA(ctx, t, proxied); err != nil {
		fmt.Printf("  ⚠ mitmproxy CA: %v\n    retry with: mpd-virt start %s\n", err, idPad)
	}
}

func setProxyCA(ctx context.Context, t host.Target, proxied bool) error {
	have, err := t.Line(ctx, "sha256sum "+proxyCAPath+" 2>/dev/null | cut -d' ' -f1 || true")
	if err != nil {
		return err
	}
	if !proxied {
		if have == "" {
			return nil
		}
		if err := sudo(ctx, t, "rm -f "+proxyCAPath+" && update-ca-certificates >/dev/null"); err != nil {
			return err
		}
		pass("mitmproxy CA removed from the VM's trust store")
		return nil
	}

	if err := gw.CheckProxyRunning(ctx); err != nil {
		return err
	}
	cert, err := gw.ProxyCA(ctx)
	if err != nil {
		return err
	}
	if have == fmt.Sprintf("%x", sha256.Sum256(cert)) {
		return nil
	}
	tmp, err := os.CreateTemp("", "mpd-proxy-ca-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(cert); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Staged as the dev user in a fresh private directory, then installed
	// root-owned by sudo: the trust store is root's.
	dir, err := t.Line(ctx, "mktemp -d /tmp/tmp.XXXXXXXXXX")
	if err != nil {
		return err
	}
	if !tmpDir.MatchString(dir) {
		return fmt.Errorf("unexpected mktemp output %q", dir)
	}
	staged := dir + "/mpd-proxy.crt"
	if err := t.Install(ctx, tmp.Name(), staged, "0644"); err != nil {
		return err
	}
	if err := sudo(ctx, t, "install -o root -g root -m 0644 "+staged+" "+proxyCAPath+
		" && rm -rf "+dir+" && update-ca-certificates >/dev/null"); err != nil {
		return err
	}
	pass("mitmproxy CA trusted in the VM (" + proxyCAPath + ")")
	return nil
}

// tmpDir is what mktemp -d prints; anything else is not put in a command.
var tmpDir = regexp.MustCompile(`^/tmp/tmp\.[A-Za-z0-9]+$`)

// proxyCAForVM converges one VM after its proxy switch changed: reached
// over ssh when it runs, otherwise left for its next start.
func proxyCAForVM(ctx context.Context, id vmid.ID, proxied bool) {
	e, err := registry.Load(id)
	if err != nil {
		return // not ours: gw-only switch
	}
	later := "its trust store follows on the next `mpd-virt start " + id.String() + "`"
	t, err := vmTarget(ctx, id, e.IP)
	if err != nil {
		fmt.Printf("  ⚠ %v — %s\n", err, later)
		return
	}
	if !t.Reachable(ctx) {
		fmt.Printf("  %s is not reachable — %s\n", id.Name(), later)
		return
	}
	syncProxyCA(ctx, t, id.String(), proxied)
}

// proxyCAOnStart converges the CA from gw's switch; does nothing when gw
// cannot be asked, rather than mistake that for "not proxied".
func proxyCAOnStart(ctx context.Context, t host.Target, id vmid.ID) {
	st := gw.Status(ctx)
	if st == nil {
		return
	}
	syncProxyCA(ctx, t, id.String(), st[id.String()].Proxied)
}

// sudo runs one root shell command in the VM.
func sudo(ctx context.Context, t host.Target, cmd string) error {
	r, err := t.Run(ctx, "sudo sh -c '"+cmd+"'")
	if err != nil {
		return err
	}
	if r.Failed() {
		return fmt.Errorf("%s: %s", cmd, r.Stderr+r.Stdout)
	}
	return nil
}
