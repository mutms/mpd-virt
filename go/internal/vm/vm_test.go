package vm

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/mutms/mpd-virt/go/internal/exec"
	"github.com/mutms/mpd-virt/go/internal/host"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

// inspectFixture is real `container inspect` output (trimmed).
const inspectFixture = `[
  {
    "configuration" : { "id" : "mpd-181", "networks" : [ { "network" : "mpdnet" } ] },
    "id" : "mpd-181",
    "status" : {
      "networks" : [ { "ipv4Address" : "10.162.2.26/24", "network" : "mpdnet" } ],
      "state" : "running"
    }
  }
]`

func TestParseIP(t *testing.T) {
	got, err := parseIP(inspectFixture)
	if err != nil || got != "10.162.2.26" {
		t.Errorf("parseIP = %q, %v; want 10.162.2.26 (mask stripped)", got, err)
	}
	bad := strings.Replace(inspectFixture, "10.162.2.26/24", "10.0.0.1 -oProxyCommand=x", 1)
	if got, err := parseIP(bad); err == nil {
		t.Errorf("a non-address must not pass, got %q", got)
	}
}

func TestParseState(t *testing.T) {
	if got := parseState(inspectFixture); got != "running" {
		t.Errorf("parseState = %q, want running", got)
	}
	if got := parseState("not json"); got != "" {
		t.Errorf("unparseable output should read as no state, got %q", got)
	}
}

func TestNotFound(t *testing.T) {
	if !notFound(exec.Result{Stderr: "Error: container not found: mpd-181\n"}) {
		t.Error("a missing container should read as not found")
	}
	if notFound(exec.Result{Stderr: "Error: XPC connection error: Connection invalid\n"}) {
		t.Error("an unavailable API server is not a missing container")
	}
}

func TestParseVersion(t *testing.T) {
	const out = `[
  {"appName":"container","buildType":"release","commit":"16e8d488","version":"1.7.1-6-g16e8d488"},
  {"appName":"container-apiserver","buildType":"release","commit":"16e8d488","version":"container-apiserver version 1.7.1 (build: release, commit: 16e8d48)"}
]`
	v, ok := parseVersion(out)
	if !ok || v != [3]int{1, 7, 1} {
		t.Errorf("parseVersion = %v, %v; want 1.7.1", v, ok)
	}
	if _, ok := parseVersion(`[{"appName":"container","version":"podman-5.4.2"}]`); ok {
		t.Error("an unparseable version should not parse")
	}
	for _, c := range []struct {
		a, b [3]int
		less bool
	}{
		{[3]int{1, 7, 0}, [3]int{1, 7, 1}, true},
		{[3]int{1, 7, 1}, [3]int{1, 7, 1}, false},
		{[3]int{2, 0, 0}, [3]int{1, 7, 1}, false},
		{[3]int{1, 6, 9}, [3]int{1, 7, 1}, true},
	} {
		if got := versionLess(c.a, c.b); got != c.less {
			t.Errorf("versionLess(%v, %v) = %v", c.a, c.b, got)
		}
	}
}

// fakeCLI stands in for `container`: inspect answers with the next state from
// states (the last one repeats), and every call is recorded.
type fakeCLI struct {
	states []string // "running", "stopped", "absent"
	calls  []string
}

func (f *fakeCLI) install(t *testing.T) {
	t.Helper()
	orig := containerCmd
	containerCmd = func(_ context.Context, args ...string) (exec.Result, error) {
		f.calls = append(f.calls, strings.Join(args, " "))
		if args[0] != "inspect" {
			return exec.Result{}, nil
		}
		st := f.states[0]
		if len(f.states) > 1 {
			f.states = f.states[1:]
		}
		if st == "absent" {
			return exec.Result{Code: 1, Stderr: "Error: container not found: " + args[1]}, nil
		}
		return exec.Result{Stdout: strings.Replace(inspectFixture, `"running"`, `"`+st+`"`, 1)}, nil
	}
	t.Cleanup(func() { containerCmd = orig })
}

func (f *fakeCLI) ran(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func stubGraceful(t *testing.T, ok bool) {
	t.Helper()
	orig := gracefulShutdown
	gracefulShutdown = func(context.Context, io.Writer, vmid.ID, *host.Target) bool { return ok }
	t.Cleanup(func() { gracefulShutdown = orig })
}

func id(t *testing.T) vmid.ID {
	t.Helper()
	v, err := vmid.Parse("181")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestStopSkipsStoppedAndAbsent(t *testing.T) {
	for _, st := range []string{"stopped", "absent"} {
		f := &fakeCLI{states: []string{st}}
		f.install(t)
		stubGraceful(t, true)
		var out bytes.Buffer
		Stop(context.Background(), &out, id(t), nil)
		if f.ran("stop") || strings.Contains(out.String(), "waiting") {
			t.Errorf("%s: nothing to stop or wait for, got calls %v, output %q", st, f.calls, out.String())
		}
	}
}

// A reachable guest shuts itself down; `container stop` is not used.
func TestStopGracefulThenWaits(t *testing.T) {
	f := &fakeCLI{states: []string{"running", "running", "stopped"}}
	f.install(t)
	stubGraceful(t, true)
	var out bytes.Buffer
	Stop(context.Background(), &out, id(t), &host.Target{})
	if f.ran("stop") {
		t.Errorf("graceful shutdown worked; container stop should not run: %v", f.calls)
	}
	if !strings.Contains(out.String(), "is off") {
		t.Errorf("expected the wait to end with the VM off, got %q", out.String())
	}
}

// An unreachable guest falls back to `container stop` with the grace period.
func TestStopFallsBackToContainerStop(t *testing.T) {
	f := &fakeCLI{states: []string{"running", "stopped"}}
	f.install(t)
	stubGraceful(t, false)
	Stop(context.Background(), io.Discard, id(t), nil)
	if !f.ran("stop --time " + stopGrace + " mpd-181") {
		t.Errorf("expected container stop with grace, got %v", f.calls)
	}
}

// A running VM is not started again.
func TestStartSkipsRunning(t *testing.T) {
	f := &fakeCLI{states: []string{"running"}}
	f.install(t)
	orig := sshReachable
	sshReachable = func(context.Context, string) bool { return true }
	t.Cleanup(func() { sshReachable = orig })
	ip, err := Start(context.Background(), io.Discard, id(t))
	if err != nil || ip != "10.162.2.26" {
		t.Fatalf("Start = %q, %v", ip, err)
	}
	if f.ran("start") {
		t.Errorf("a running VM should not be started: %v", f.calls)
	}
}
