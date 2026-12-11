package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/vm"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

func mustID(t *testing.T, s string) vmid.ID {
	t.Helper()
	id, err := vmid.Parse(s)
	if err != nil {
		t.Fatalf("vmid.Parse(%q): %v", s, err)
	}
	return id
}

// renderRow paints a row green only when the VM is reachable now (SSH up) AND
// registered with gw AND colour is on; any one off leaves the row plain.
func TestRenderRow(t *testing.T) {
	e := registry.Entry{ID: mustID(t, "150"), IP: "10.161.0.20"}

	reg := gw.VMState{Peer: true}
	green := renderRow(e, "up", reg, true)
	if !strings.HasPrefix(green, ansiGreen) || !strings.HasSuffix(green, ansiReset+"\n") {
		t.Errorf("reachable registered row is not wrapped in green/reset: %q", green)
	}
	if strings.Contains(strings.TrimSuffix(green, "\n"), "\n") {
		t.Errorf("coloured row has an interior newline: %q", green)
	}
	for _, tc := range []struct {
		name         string
		ssh          string
		onGW, colour bool
	}{
		{"not registered", "up", false, true},
		{"colour off", "up", true, false},
		{"stopped but registered", "stopped", true, true},
		{"down but registered", "down", true, true},
	} {
		if got := renderRow(e, tc.ssh, gw.VMState{Peer: tc.onGW}, tc.colour); strings.Contains(got, "\033[") {
			t.Errorf("%s: row should be uncoloured, got %q", tc.name, got)
		}
	}
}

func stubVMState(t *testing.T, st vm.State) {
	t.Helper()
	orig := vmState
	vmState = func(context.Context, vmid.ID) vm.State { return st }
	t.Cleanup(func() { vmState = orig })
}

// A stopped or absent container shows its state and is never dialed: the
// blackhole IP would hang the test if it were.
func TestEntryStateOffSkipsDial(t *testing.T) {
	for _, st := range []vm.State{vm.Stopped, vm.Absent} {
		stubVMState(t, st)
		e := registry.Entry{ID: mustID(t, "150"), IP: "10.255.255.1"}
		if got := entryState(context.Background(), e); got != string(st) {
			t.Errorf("state %q: entryState = %q (no dial expected)", st, got)
		}
	}
}

// Running or unknown is dialed; with no IP the dial answers "?" at once.
func TestEntryStateRunningFallsThroughToDial(t *testing.T) {
	for _, st := range []vm.State{vm.Running, vm.Unknown} {
		stubVMState(t, st)
		e := registry.Entry{ID: mustID(t, "151")}
		if got := entryState(context.Background(), e); got != "?" {
			t.Errorf("state %q should be dialed; entryState = %q, want ?", st, got)
		}
	}
}

// The description is the last column; without one the row has no trailing
// spaces.
func TestRenderRowDescription(t *testing.T) {
	e := registry.Entry{ID: mustID(t, "150"), IP: "10.161.0.20", Description: "moodle 5.0 plugins"}
	if got := renderRow(e, "up", gw.VMState{}, false); !strings.HasSuffix(got, "up       moodle 5.0 plugins\n") {
		t.Errorf("row %q", got)
	}
	if got := renderRow(e, "up", gw.VMState{Proxied: true}, false); !strings.HasSuffix(got, "up       [proxied] moodle 5.0 plugins\n") {
		t.Errorf("proxied row %q", got)
	}
	e.Description = ""
	if got := renderRow(e, "up", gw.VMState{}, false); !strings.HasSuffix(got, "up\n") {
		t.Errorf("row %q", got)
	}
}

// A locked VM reads "locked" in the SSH column whatever the probe said, and
// is red, never green.
func TestRenderRowLocked(t *testing.T) {
	e := registry.Entry{ID: mustID(t, "150"), IP: "10.161.0.20"}
	st := gw.VMState{Peer: true, Locked: true}
	got := renderRow(e, "up", st, true)
	if !strings.HasPrefix(got, ansiRed) || !strings.Contains(got, " locked") || strings.Contains(got, " up") {
		t.Errorf("locked row %q", got)
	}
	if got := renderRow(e, "stopped", st, false); strings.Contains(got, "\033[") || !strings.Contains(got, " locked") {
		t.Errorf("uncoloured locked row %q", got)
	}
}
