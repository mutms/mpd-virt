package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/mutms/mpd-virt/go/internal/ca"
	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/spf13/cobra"
)

// A name is <label>[.<label>…].mpd.test, lower case.
var certName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+mpd\.test$`)

// vmZoneName is a VM's zone or anything under it: the VM's own CA signs
// those, inside the VM.
var vmZoneName = regexp.MustCompile(`(^|\.)[0-9]{3}\.mpd\.test$`)

// checkCertName accepts a name under mpd.test that no VM zone owns.
func checkCertName(name string) error {
	if !certName.MatchString(name) {
		return fmt.Errorf("invalid name %q: want <name>.mpd.test", name)
	}
	if vmZoneName.MatchString(name) {
		return fmt.Errorf("%q is inside a VM's zone: the VM signs its own certificates", name)
	}
	return nil
}

// certCmd issues a leaf certificate from the root CA for a machine outside
// the VMs — a LAN server named with `mpd-virt gw server add`. Every run
// issues a new key and certificate; installing them is up to you.
func certCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "cert <name.mpd.test>…",
		Short: "Issue a certificate for a LAN server, e.g. `mpd-virt cert git.mpd.test`",
		Long: "Issues a server certificate for the names given (DNS names under mpd.test,\n" +
			"outside any VM zone), signed by the root CA on this Mac. Writes\n" +
			"~/.mpd-virt/certs/<first name>.pem and <first name>-key.pem, replacing\n" +
			"earlier ones. Valid for 397 days or until the root expires, whichever is\n" +
			"sooner. The server also needs the root: `mpd-virt ca`.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, n := range args {
				if err := checkCertName(n); err != nil {
					return err
				}
			}
			certPath := filepath.Join(paths.Certs(), args[0]+".pem")
			keyPath := filepath.Join(paths.Certs(), args[0]+"-key.pem")
			if err := os.MkdirAll(paths.Certs(), 0o700); err != nil {
				return err
			}
			if err := ca.IssueLeaf(args, certPath, keyPath); err != nil {
				return err
			}
			pass("certificate " + certPath)
			pass("key         " + keyPath)
			return nil
		},
	}
}
