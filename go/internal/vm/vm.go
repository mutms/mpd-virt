// Package vm drives mpd VMs as Apple containers through the `container` CLI:
// create, start, stop, delete, and reading their state and address. Under
// dev/ on Linux the same CLI is a wrapper over podman.
package vm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/mutms/mpd-virt/go/internal/exec"
	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/mutms/mpd-virt/go/internal/host"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

// DefaultImage is the image `create` runs, built locally by
// container/bin/build.sh; nothing is pulled. The localhost/ prefix keeps
// Apple's CLI from expanding a bare name to a Docker Hub reference.
const DefaultImage = "localhost/mpd-vm"

// State is a VM's container state.
type State string

const (
	Unknown State = ""        // the CLI could not say
	Running State = "running" // up
	Stopped State = "stopped" // exists, not running
	Absent  State = "absent"  // no container by that name
)

// containerCmd runs `container args…`, capturing its output. A var so tests
// can stand in for the CLI.
var containerCmd = func(ctx context.Context, args ...string) (exec.Result, error) {
	return exec.Capture(ctx, exec.Cmd{Name: "container", Args: args})
}

// GetState reports the VM's container state.
func GetState(ctx context.Context, id vmid.ID) State {
	r, err := containerCmd(ctx, "inspect", id.Name())
	if err != nil {
		return Unknown
	}
	if r.Failed() {
		if notFound(r) {
			return Absent
		}
		return Unknown
	}
	switch parseState(r.Stdout) {
	case "running":
		return Running
	case "stopped":
		return Stopped
	}
	return Unknown
}

// IP is the VM's current address, "" when it has none (stopped). `container`
// hands out the next free address on every start, so this is the one source.
func IP(ctx context.Context, id vmid.ID) string {
	r, err := containerCmd(ctx, "inspect", id.Name())
	if err != nil || r.Failed() {
		return ""
	}
	ip, _ := parseIP(r.Stdout)
	return ip
}

// CreateOpts are create's knobs.
type CreateOpts struct {
	Image  string
	Memory string
	CPUs   int
	User   string // the dev user to create, the Mac's own
	PubKey string // authorized for User
}

// Create runs a fresh VM on mpdnet, seeds the dev user, mpd's ownership and
// the gateway tunnel's config over `container exec`, registers the VM with
// gw, and returns its address.
func Create(ctx context.Context, out io.Writer, id vmid.ID, opts CreateOpts) (string, error) {
	name := id.Name()
	if err := checkVersion(ctx); err != nil {
		return "", err
	}
	if err := gw.CheckRunning(ctx); err != nil {
		return "", err
	}
	gwKey, err := gw.PubKey(ctx)
	if err != nil {
		return "", err
	}
	if r, err := containerCmd(ctx, "image", "inspect", opts.Image); err != nil {
		return "", err
	} else if r.Failed() {
		return "", fmt.Errorf("no %s image — build it first:\n    ~/Developer/mpd-virt/container/bin/build.sh", opts.Image)
	}
	if GetState(ctx, id) != Absent {
		return "", fmt.Errorf("a container named %s already exists — delete it first:\n    container delete --force %s", name, name)
	}

	// --read-only-path NONE: a container gets /proc/sys read-only by default,
	// and this is a VM — podman, WireGuard and sysctl.d all write there.
	fmt.Fprintf(out, "  ▶ container run --name %s (%s on %s, %s, %d cpus)\n", name, opts.Image, gw.Network, opts.Memory, opts.CPUs)
	// --dns-domain registers mpd-<NNN>.mpdvm.test; Apple fixes it at creation.
	if r, err := containerCmd(ctx, "run", "-d", "--name", name, "--cap-add", "ALL", "--read-only-path", "NONE",
		"--dns-domain", vmid.DNSDomain, "--network", gw.Network, "--memory", opts.Memory, "--cpus", strconv.Itoa(opts.CPUs), opts.Image); err != nil {
		return "", err
	} else if r.Failed() {
		return "", fmt.Errorf("`container run` for %s failed: %s", name, shortErr(r))
	}

	fmt.Fprintf(out, "  … waiting for systemd in %s\n", name)
	if err := waitSystemd(ctx, name); err != nil {
		return "", err
	}

	fmt.Fprintf(out, "  … provisioning dev user %s (sudo + key)\n", opts.User)
	if err := seedIdentity(ctx, name, opts.User, opts.PubKey); err != nil {
		return "", err
	}

	// The VM's tunnel key is made here rather than by mpd --vm-setup, so gw
	// knows the VM before vm-setup needs the network.
	fmt.Fprintf(out, "  … registering %s with %s\n", name, gw.Name)
	vmKey, err := seedMPD(ctx, name, opts.User, gwKey)
	if err != nil {
		return "", err
	}
	if err := gw.AddPeer(ctx, id, vmKey); err != nil {
		return "", err
	}

	ip := IP(ctx, id)
	if ip == "" {
		return "", fmt.Errorf("%s is up but `container inspect` reported no address", name)
	}
	return ip, nil
}

// startWait bounds the wait for a started VM to answer ssh.
const startWait = 90 * time.Second

// Start starts the VM unless it is running, and returns its address once it
// answers ssh.
func Start(ctx context.Context, out io.Writer, id vmid.ID) (string, error) {
	switch GetState(ctx, id) {
	case Running:
		fmt.Fprintf(out, "  ✓ %s is already running\n", id.Name())
	case Absent:
		return "", fmt.Errorf("there is no container %s", id.Name())
	default:
		fmt.Fprintf(out, "  ▶ container start %s\n", id.Name())
		if r, err := containerCmd(ctx, "start", id.Name()); err != nil {
			return "", err
		} else if r.Failed() {
			return "", fmt.Errorf("`container start %s` failed: %s", id.Name(), shortErr(r))
		}
	}
	deadline := time.Now().Add(startWait)
	waited := false
	for {
		if ip := IP(ctx, id); ip != "" && sshReachable(ctx, ip) {
			return ip, nil
		}
		if !time.Now().Before(deadline) {
			return "", fmt.Errorf("%s did not answer ssh within %s", id.Name(), startWait)
		}
		if !waited {
			fmt.Fprintf(out, "  … waiting for %s to come up\n", id.Name())
			waited = true
		}
		time.Sleep(2 * time.Second)
	}
}

// stopWait bounds the wait for the VM to go off; stopGrace is how long
// `container stop` lets systemd shut down before it kills the VM (the CLI's
// own 5 s is too short for databases).
const (
	stopWait  = 90 * time.Second
	stopGrace = "30"
)

// Stop shuts the VM down from inside (sudo systemctl poweroff over t) and
// waits until it is off. When the guest cannot be reached — or t is nil —
// `container stop` does it instead.
func Stop(ctx context.Context, out io.Writer, id vmid.ID, t *host.Target) {
	switch GetState(ctx, id) {
	case Stopped:
		fmt.Fprintf(out, "  ✓ %s is already stopped\n", id.Name())
		return
	case Absent:
		fmt.Fprintf(out, "  ✓ %s does not exist\n", id.Name())
		return
	}
	if !gracefulShutdown(ctx, out, id, t) {
		fmt.Fprintf(out, "  ▶ container stop %s\n", id.Name())
		if r, err := containerCmd(ctx, "stop", "--time", stopGrace, id.Name()); err == nil && r.Failed() {
			fmt.Fprintf(out, "    … %s (continuing)\n", shortErr(r))
		}
	}
	deadline := time.Now().Add(stopWait)
	waited := false
	for {
		if st := GetState(ctx, id); st == Stopped || st == Absent {
			if waited {
				fmt.Fprintf(out, "  ✓ %s is off\n", id.Name())
			}
			return
		}
		if !time.Now().Before(deadline) {
			fmt.Fprintf(out, "  ⚠ %s hasn't gone off after %s — it may still be shutting down\n", id.Name(), stopWait)
			return
		}
		if !waited {
			fmt.Fprintf(out, "  … waiting for %s to power off (Ctrl-C aborts)\n", id.Name())
			waited = true
		}
		time.Sleep(2 * time.Second)
	}
}

// gracefulShutdown powers the guest off over ssh, reporting whether it was
// reached. The command's own exit is ignored: the session dies with the
// guest. A var so tests can drive Stop without a live VM.
var gracefulShutdown = func(ctx context.Context, out io.Writer, id vmid.ID, t *host.Target) bool {
	if t == nil || !t.Reachable(ctx) {
		return false
	}
	fmt.Fprintf(out, "  ▶ %s: sudo systemctl poweroff (in-guest)\n", id.Name())
	_, _ = t.Run(ctx, "sudo systemctl poweroff")
	return true
}

// Delete deletes the container; it must be stopped first.
func Delete(ctx context.Context, out io.Writer, id vmid.ID) error {
	fmt.Fprintf(out, "  ▶ container delete %s\n", id.Name())
	r, err := containerCmd(ctx, "delete", id.Name())
	if err != nil {
		return err
	}
	if r.Failed() {
		return fmt.Errorf("`container delete %s` failed: %s", id.Name(), shortErr(r))
	}
	return nil
}

// sshReachable reports whether ip accepts a TCP connection on port 22. A var
// so tests can stand in for the network.
var sshReachable = func(ctx context.Context, ip string) bool {
	d := net.Dialer{Timeout: 2 * time.Second}
	c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, "22"))
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// minVersion is the oldest `container` create accepts: the CLI moves fast and
// ships security fixes, so the answer to an old one is "update".
var minVersion = [3]int{1, 7, 1}

// checkVersion refuses a `container` CLI older than minVersion. A version that
// cannot be read (a dev build, the podman wrapper) passes.
func checkVersion(ctx context.Context) error {
	r, err := containerCmd(ctx, "system", "version", "--format", "json")
	if err != nil {
		return fmt.Errorf("the `container` CLI is not available: %w", err)
	}
	have, ok := parseVersion(r.Stdout)
	if !ok || !versionLess(have, minVersion) {
		return nil
	}
	return fmt.Errorf("Apple `container` %d.%d.%d is too old — mpd-virt needs %d.%d.%d or later.\n    Update it: https://github.com/apple/container/releases",
		have[0], have[1], have[2], minVersion[0], minVersion[1], minVersion[2])
}

// waitSystemd blocks until the container's systemd has booted ("running", or
// "degraded": up with a unit failed).
func waitSystemd(ctx context.Context, name string) error {
	deadline := time.Now().Add(90 * time.Second)
	for {
		r, _ := containerCmd(ctx, "exec", name, "sh", "-c", "systemctl is-system-running")
		switch strings.TrimSpace(r.Stdout) {
		case "running", "degraded":
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%s did not finish booting systemd in time (last state: %q)", name, strings.TrimSpace(r.Stdout))
		}
		time.Sleep(2 * time.Second)
	}
}

// seedIdentity adds the dev user with passwordless sudo and the authorized
// key, so the VM can be reached over ssh.
func seedIdentity(ctx context.Context, name, user, pubkey string) error {
	sudoers := "/etc/sudoers.d/90-" + user
	authKeys := "/home/" + user + "/.ssh/authorized_keys"
	steps := [][]string{
		{"sh", "-c", fmt.Sprintf("id %s >/dev/null 2>&1 || useradd --create-home --shell /bin/bash %s", user, user)},
		{"usermod", "-aG", "sudo", user},
		{"sh", "-c", fmt.Sprintf("printf '%%s ALL=(ALL) NOPASSWD:ALL\\n' %s > %s", user, sudoers)},
		{"chmod", "0440", sudoers},
		{"install", "-d", "-m", "700", "-o", user, "-g", user, "/home/" + user + "/.ssh"},
		{"sh", "-c", fmt.Sprintf("printf '%%s\\n' %s > %s", shellQuote(pubkey), authKeys)},
		{"chmod", "600", authKeys},
		{"chown", user + ":" + user, authKeys},
	}
	for _, step := range steps {
		if r, err := containerCmd(ctx, append([]string{"exec", name}, step...)...); err != nil {
			return err
		} else if r.Failed() {
			return fmt.Errorf("provisioning %s failed at `%s`: %s", name, strings.Join(step, " "), shortErr(r))
		}
	}
	return nil
}

// seedMPD does what bootstrap/30-mpd-build.sh does beyond the build the image
// already has (hand /opt/mpd and /var/lib/mpd to the dev user, the shell
// include), tells mpd about the gateway (/etc/mpd/gw.json, which makes the VM
// managed) and makes the WireGuard key. Returns the VM's public key.
func seedMPD(ctx context.Context, name, user, gwKey string) (string, error) {
	script := fmt.Sprintf(`set -e
u=%[1]s
chown -R "$u:$u" /opt/mpd
install -d -o "$u" -g "$u" -m 0755 /var/lib/mpd
rc=/home/$u/.bashrc
inc='[ -f /opt/mpd/assets/vm/lib/bashrc-include.sh ] && . /opt/mpd/assets/vm/lib/bashrc-include.sh  # mpd shell'
if ! grep -qxF "$inc" "$rc" 2>/dev/null; then
  { printf '%%s\n' "$inc"; cat "$rc" 2>/dev/null || true; } > "$rc.new"
  mv "$rc.new" "$rc"
  chown "$u:$u" "$rc"
fi
install -d -m 0755 /etc/mpd
printf '{"public_key": "%%s"}\n' %[2]s > /etc/mpd/gw.json
install -d -m 0700 /etc/wireguard
[ -s /etc/wireguard/mpd.key ] || (umask 077; wg genkey > /etc/wireguard/mpd.key)
wg pubkey < /etc/wireguard/mpd.key
`, shellQuote(user), shellQuote(gwKey))
	r, err := containerCmd(ctx, "exec", name, "sh", "-c", script)
	if err != nil {
		return "", err
	}
	if r.Failed() {
		return "", fmt.Errorf("preparing mpd in %s failed: %s", name, shortErr(r))
	}
	return strings.TrimSpace(r.Stdout), nil
}

// --- parsing `container` output --------------------------------------------

// notFound tells a missing container ("container not found: mpd-181") from the
// CLI or its API server being unavailable.
func notFound(r exec.Result) bool {
	return strings.Contains(strings.ToLower(r.Stderr+r.Stdout), "container not found")
}

// inspected is the part of `container inspect` JSON mpd-virt reads.
type inspected []struct {
	Status struct {
		State    string `json:"state"`
		Networks []struct {
			IPv4Address string `json:"ipv4Address"`
		} `json:"networks"`
	} `json:"status"`
}

func parseState(stdout string) string {
	var vms inspected
	if json.Unmarshal([]byte(stdout), &vms) != nil {
		return ""
	}
	for _, v := range vms {
		if v.Status.State != "" {
			return v.Status.State
		}
	}
	return ""
}

// parseIP returns the first address, CIDR mask stripped. It must be a literal
// IPv4 address: it ends up in the registry and on ssh command lines.
func parseIP(stdout string) (string, error) {
	var vms inspected
	if err := json.Unmarshal([]byte(stdout), &vms); err != nil {
		return "", fmt.Errorf("parsing container inspect JSON: %w", err)
	}
	for _, v := range vms {
		for _, n := range v.Status.Networks {
			addr, _, _ := strings.Cut(strings.TrimSpace(n.IPv4Address), "/")
			if a, err := netip.ParseAddr(addr); err == nil && a.Is4() {
				return a.String(), nil
			}
		}
	}
	return "", fmt.Errorf("no IPv4 address in inspect output")
}

// parseVersion reads the CLI's own entry ("appName": "container") of `container
// system version --format json`; anything after the three numbers is ignored.
func parseVersion(stdout string) ([3]int, bool) {
	var comps []struct {
		AppName string `json:"appName"`
		Version string `json:"version"`
	}
	if json.Unmarshal([]byte(stdout), &comps) != nil {
		return [3]int{}, false
	}
	for _, c := range comps {
		if c.AppName != "container" {
			continue
		}
		var v [3]int
		if n, _ := fmt.Sscanf(strings.TrimSpace(c.Version), "%d.%d.%d", &v[0], &v[1], &v[2]); n == 3 {
			return v, true
		}
	}
	return [3]int{}, false
}

func versionLess(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// shortErr collapses a failed command's output to one line.
func shortErr(r exec.Result) string {
	s := strings.TrimSpace(r.Stderr)
	if s == "" {
		s = strings.TrimSpace(r.Stdout)
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return "non-zero exit"
	}
	return s
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
