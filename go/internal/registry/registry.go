// Package registry is the source of truth for which VMs mpd-virt knows
// about: one JSON record per VM at ~/.mpd-virt/<NNN>/vm.json, pretty-printed
// so it opens and reviews cleanly in an editor. The id itself is the
// directory name, the authoritative source; the "id" in the file is for the
// human reading it. Fields older versions wrote (backend, user, notes) are
// ignored.
package registry

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"sort"
	"strings"

	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/vmid"
)

// Entry is one VM's record: its last known address, a Description given at
// create, and AuthorizedKeys, the developer's own extra ssh public keys to
// authorize on the VM (a second device, a CI runner). Both are edited by
// hand in vm.json afterwards.
type Entry struct {
	ID             vmid.ID
	IP             string
	Description    string
	AuthorizedKeys []string
}

// record is the on-disk shape of vm.json, field order fixed for a stable,
// readable file.
type record struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	IP             string   `json:"ip"`
	Description    string   `json:"description"`
	AuthorizedKeys []string `json:"authorized_keys"`
}

// Save writes vm.json, creating the <NNN>/ directory as needed. An empty
// Description and a nil AuthorizedKeys keep what the file already has: the
// verbs only ever record the address, and must not wipe hand edits.
func Save(e Entry) error {
	if err := os.MkdirAll(paths.VMDir(e.ID), 0o700); err != nil {
		return err
	}
	keys, desc := e.AuthorizedKeys, e.Description
	if prev, err := Load(e.ID); err == nil {
		if keys == nil {
			keys = prev.AuthorizedKeys
		}
		if desc == "" {
			desc = prev.Description
		}
	}
	// [] rather than null: the field is always there, ready to edit.
	if keys == nil {
		keys = []string{}
	}
	body, err := json.MarshalIndent(record{
		ID:             e.ID.String(),
		Name:           e.ID.Name(),
		IP:             e.IP,
		Description:    desc,
		AuthorizedKeys: keys,
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(paths.VMRecord(e.ID), append(body, '\n'), 0o600)
}

// Exists reports whether a VM's record is present (no parsing).
func Exists(id vmid.ID) bool {
	_, err := os.Stat(paths.VMRecord(id))
	return err == nil
}

// Load reads and parses a VM's vm.json. It errors if the file is missing or
// invalid. The id is taken from the caller (the directory name is
// authoritative); a mismatched "id" inside the file is refused rather than
// obeyed, the same spirit as the value checks below.
func Load(id vmid.ID) (Entry, error) {
	body, err := os.ReadFile(paths.VMRecord(id))
	if err != nil {
		if os.IsNotExist(err) {
			return Entry{}, fmt.Errorf("%s does not exist (no %s) — create it with: mpd-virt create %s", id.Name(), paths.VMRecord(id), id.String())
		}
		return Entry{}, err
	}
	var rec record
	if err := json.Unmarshal(body, &rec); err != nil {
		return Entry{}, fmt.Errorf("registry entry for %s: %s is not valid JSON: %w", id.Name(), paths.VMRecord(id), err)
	}
	if rec.ID != "" && rec.ID != id.String() {
		return Entry{}, fmt.Errorf("registry entry for %s: file says id %q — the directory name is authoritative, fix the file", id.Name(), rec.ID)
	}

	// The address flows into ssh command lines, so a mangled one is refused
	// here rather than obeyed downstream.
	ip := strings.TrimSpace(rec.IP)
	if a, err := netip.ParseAddr(ip); err != nil || !a.Is4() {
		return Entry{}, fmt.Errorf("registry entry for %s: ip %q is not an IPv4 address", id.Name(), ip)
	}
	keys := rec.AuthorizedKeys
	if len(keys) == 0 {
		keys = nil
	}
	return Entry{ID: id, IP: ip, Description: strings.TrimSpace(rec.Description), AuthorizedKeys: keys}, nil
}

// Remove deletes a VM's <NNN>/ dir entirely. It does not touch
// ~/.mpd-virt/conf/, so a VM created again at the same id reuses the
// root CA. No-op if the dir is absent.
func Remove(id vmid.ID) error {
	err := os.RemoveAll(paths.VMDir(id))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// List returns every VM's entry, sorted by id. It scans ~/.mpd-virt
// for <NNN>/vm.json records; anything that is not a valid id directory (conf/, …)
// or lacks a loadable record is skipped. An absent root is an empty list, not
// an error.
func List() ([]Entry, error) {
	dirents, err := os.ReadDir(paths.Root())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Entry
	for _, d := range dirents {
		if !d.IsDir() {
			continue
		}
		id, err := vmid.Parse(d.Name())
		if err != nil {
			continue // not an <NNN> VM dir (e.g. conf/)
		}
		e, err := Load(id)
		if err != nil {
			continue // no or incomplete record
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
