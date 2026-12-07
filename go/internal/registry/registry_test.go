package registry

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/mutms/mpd-virt/go/internal/paths"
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

// A saved entry round-trips through vm.json, and the file is the pretty,
// reviewable shape the refactor is for: real JSON with the derived name and the
// three-digit id as a string.
func TestSaveLoadRoundTrip(t *testing.T) {
	t.Setenv("MPD_VIRT_TEST_ROOT", t.TempDir())
	id := mustID(t, "150")
	in := Entry{ID: id, IP: "10.1.10.150"}
	if err := Save(in); err != nil {
		t.Fatal(err)
	}

	got, err := Load(id)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, in) {
		t.Errorf("round-trip = %+v, want %+v", got, in)
	}

	body, err := os.ReadFile(paths.VMRecord(id))
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		ID, Name, IP   string
		AuthorizedKeys []string `json:"authorized_keys"`
	}
	if err := json.Unmarshal(body, &rec); err != nil {
		t.Fatalf("vm.json is not valid JSON: %v", err)
	}
	if rec.ID != "150" || rec.Name != "mpd-150" {
		t.Errorf("id/name in file = %q/%q, want 150/mpd-150", rec.ID, rec.Name)
	}
	// An entry with no keys still writes the field as [] (a ready-to-edit
	// placeholder), not null or absent.
	if rec.AuthorizedKeys == nil {
		t.Errorf("authorized_keys should render as [] when empty:\n%s", body)
	}
	if !strings.Contains(string(body), "\n  ") {
		t.Errorf("vm.json is not pretty-printed:\n%s", body)
	}
}

// authorized_keys round-trip, and its stickiness: a start-shaped Save (no keys)
// preserves the hand-edited list.
func TestAuthorizedKeys(t *testing.T) {
	t.Setenv("MPD_VIRT_TEST_ROOT", t.TempDir())
	id := mustID(t, "153")
	keys := []string{"ssh-ed25519 AAAAC3Nz warpgate", "ssh-rsa AAAAB3Nz laptop"}
	if err := Save(Entry{ID: id, IP: "10.1.10.153", AuthorizedKeys: keys}); err != nil {
		t.Fatal(err)
	}
	if e, _ := Load(id); !reflect.DeepEqual(e.AuthorizedKeys, keys) {
		t.Errorf("keys round-trip = %v, want %v", e.AuthorizedKeys, keys)
	}
	// A key-less Save (as start does on an IP change) keeps them.
	if err := Save(Entry{ID: id, IP: "10.1.10.154"}); err != nil {
		t.Fatal(err)
	}
	if e, _ := Load(id); !reflect.DeepEqual(e.AuthorizedKeys, keys) {
		t.Errorf("keys after key-less Save = %v, want %v (sticky)", e.AuthorizedKeys, keys)
	}
}

// A record from an older version, with backend/user/notes, still loads.
func TestLoadOldRecord(t *testing.T) {
	t.Setenv("MPD_VIRT_TEST_ROOT", t.TempDir())
	id := mustID(t, "151")
	_ = os.MkdirAll(paths.VMDir(id), 0o700)
	old := `{"id":"151","name":"mpd-151","backend":"proxmox","ip":"10.1.10.151","user":"skodak","notes":"acme","authorized_keys":[]}`
	if err := os.WriteFile(paths.VMRecord(id), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if e, err := Load(id); err != nil || e.IP != "10.1.10.151" {
		t.Errorf("Load(old) = %+v, %v", e, err)
	}
}

// A missing record, a mangled address, and an id that disagrees with its
// directory are all refused — the record flows into ssh command lines, so a bad
// one is caught here, not obeyed downstream.
func TestLoadRejects(t *testing.T) {
	t.Setenv("MPD_VIRT_TEST_ROOT", t.TempDir())
	id := mustID(t, "152")

	if _, err := Load(id); err == nil {
		t.Error("missing record should error")
	}

	dir := paths.VMDir(id)
	_ = os.MkdirAll(dir, 0o700)
	write := func(s string) {
		if err := os.WriteFile(paths.VMRecord(id), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(`{"id":"152","ip":"not-an-ip","user":"skodak"}`)
	if _, err := Load(id); err == nil {
		t.Error("a non-IPv4 ip should be refused")
	}
	write(`{"id":"999","ip":"10.1.10.152","user":"skodak"}`)
	if _, err := Load(id); err == nil {
		t.Error("an id that disagrees with the directory should be refused")
	}
	write(`{"id":"152","ip":"10.1.10.152","user":"skodak"}`)
	if _, err := Load(id); err != nil {
		t.Errorf("a valid record should load: %v", err)
	}
}

// The description given at create survives the address-only saves the
// other verbs make.
func TestDescriptionKept(t *testing.T) {
	t.Setenv("MPD_VIRT_TEST_ROOT", t.TempDir())
	id := mustID(t, "150")
	if err := Save(Entry{ID: id, IP: "10.1.10.150", Description: "moodle 5.0 plugins"}); err != nil {
		t.Fatal(err)
	}
	if err := Save(Entry{ID: id, IP: "10.1.10.151"}); err != nil {
		t.Fatal(err)
	}
	got, err := Load(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Description != "moodle 5.0 plugins" || got.IP != "10.1.10.151" {
		t.Errorf("got %+v", got)
	}
}
