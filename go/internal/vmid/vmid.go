// Package vmid derives everything predictable about a VM from its id NNN:
// the hostname mpd-<NNN> and the DNS zone <NNN>.mpd.test.
//
// The range starts at 100 on purpose: every id is exactly three digits, so
// the very same characters appear everywhere the id does — the hostname,
// the DNS zone, the registry directory, the third octet of the VM's
// 10.163.<NNN>.0/24 subnet and the last octet of its tunnel address.
//
// The VM's address on mpdnet is deliberately NOT here: the runtime assigns
// it (see internal/vm).
package vmid

import (
	"fmt"
	"strconv"
)

// Min and Max bound a VM id.
const (
	Min = 100
	Max = 254
)

// ID is a validated VM id, 100-254.
type ID int

// Parse validates an id string and returns it. An id is 100-254: it doubles
// as the VM's subnet octet (255 is the broadcast address), and starting at
// 100 keeps every id exactly three digits — the same string everywhere.
func Parse(s string) (ID, error) {
	n, err := strconv.Atoi(s)
	if err != nil || strconv.Itoa(n) != s {
		return 0, fmt.Errorf("id %q must be a plain number (e.g. 130)", s)
	}
	if n < Min || n > Max {
		return 0, fmt.Errorf("id %d out of range — a VM id is 100-254", n)
	}
	return ID(n), nil
}

// String is the id's three digits ("135") — the one form used everywhere:
// hostname, DNS zone, registry directory, and both address octets.
func (id ID) String() string { return strconv.Itoa(int(id)) }

// Name is the VM's hostname, mpd-<NNN>.
func (id ID) Name() string { return "mpd-" + id.String() }

// DNSDomain is the Apple container DNS domain VMs are created in.
const DNSDomain = "mpdvm.test"

// DNSName is the VM's name in Apple's container DNS, mpd-<NNN>.mpdvm.test.
// The Mac reaches the VM's ssh by it, and its host key is pinned under it.
func (id ID) DNSName() string { return id.Name() + "." + DNSDomain }

// Zone is the VM's DNS zone, <NNN>.mpd.test.
func (id ID) Zone() string { return id.String() + ".mpd.test" }
