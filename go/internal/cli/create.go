package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mutms/mpd-virt/go/internal/backend"
	"github.com/mutms/mpd-virt/go/internal/backends"
	"github.com/mutms/mpd-virt/go/internal/ca"
	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/vmid"
	"github.com/spf13/cobra"
)

// createCmd runs a fresh VM from the mpd-vm image on mpdnet, registers it with
// the gateway, and sets it up over SSH.
func createCmd() *cobra.Command {
	var username, image, memory, pubkeyPath string
	var cpus int
	cmd := &cobra.Command{
		Use:   "create <NNN>",
		Short: "Create a VM from the mpd-vm image and set it up",
		Long: "Runs mpd-<NNN> from the mpd-vm image (container/bin/build.sh) on the\n" +
			"mpdnet network, registers it with the gateway container (gateway/bin/start.sh)\n" +
			"and runs `mpd --vm-setup` in it.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := vmid.Parse(args[0])
			if err != nil {
				return err
			}
			if err := clearLeftoverState(id); err != nil {
				return err
			}
			// A new VM has a new host key: a pin left from an earlier VM at
			// this number would refuse it.
			if err := os.Remove(paths.KnownHosts(id)); err != nil && !os.IsNotExist(err) {
				return err
			}
			pubkey, err := readPubKey(pubkeyPath)
			if err != nil {
				return err
			}
			// The CAs first: an unusable root stops create before any
			// container exists.
			if err := ca.LoadOrGenerateVM(id); err != nil {
				return err
			}
			ip, err := backend.Create(cmd.Context(), cmd.OutOrStdout(), id, backends.Container, backend.CreateOpts{
				Image: image, Memory: memory, CPUs: cpus, User: username, PubKey: pubkey,
			})
			if err != nil {
				return err
			}
			fmt.Printf("created %s → %s\n", id.Name(), ip)
			return runAdopt(cmd.Context(), id, ip, username, backends.Container)
		},
	}
	cmd.Flags().StringVar(&username, "username", defaultUser(), "dev user to create on the VM")
	cmd.Flags().StringVar(&image, "image", backends.DefaultContainerImage(), "image to run")
	cmd.Flags().StringVar(&memory, "memory", "12g", "memory")
	cmd.Flags().IntVar(&cpus, "cpus", 8, "virtual CPUs")
	cmd.Flags().StringVar(&pubkeyPath, "pubkey", "", "public key to authorize (default ~/.ssh/id_ed25519.pub, then id_rsa.pub)")
	return cmd
}

// readPubKey loads the public key to seed into the new VM. An explicit --pubkey
// path wins; otherwise it tries the usual ~/.ssh defaults — the key ssh will
// present to the VM when adoption connects.
func readPubKey(path string) (string, error) {
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		for _, name := range []string{"id_ed25519.pub", "id_rsa.pub", "id_ecdsa.pub"} {
			p := filepath.Join(home, ".ssh", name)
			if _, err := os.Stat(p); err == nil {
				path = p
				break
			}
		}
		if path == "" {
			return "", fmt.Errorf("no default SSH public key in ~/.ssh — pass one with --pubkey")
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading public key %s: %w", path, err)
	}
	key := strings.TrimSpace(string(b))
	if key == "" {
		return "", fmt.Errorf("public key %s is empty", path)
	}
	return key, nil
}

// clearLeftoverState handles ~/.mpd-virt/<NNN>/ already being there. A
// registry entry means an adopted VM — stop. Without one, offer to delete
// it: a host key pinned there does not match the new VM.
func clearLeftoverState(id vmid.ID) error {
	dir := paths.VMDir(id)
	if _, err := os.Stat(dir); err != nil {
		return nil
	}
	if _, err := os.Stat(paths.VMRecord(id)); err == nil {
		return fmt.Errorf(`%s is already adopted (registry entry at %s).

    mpd-virt remove %s

then create again.`, id.Name(), paths.VMRecord(id), id.String())
	}

	fmt.Printf("%s has host-side state at %s, but no registry entry.\n", id.Name(), dir)
	fmt.Printf("Delete it to continue.\n\n")
	if !confirmWord("delete") {
		return fmt.Errorf("aborted — nothing changed")
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("could not delete %s: %w", dir, err)
	}
	fmt.Printf("  ✓ %s deleted\n", dir)
	return nil
}
