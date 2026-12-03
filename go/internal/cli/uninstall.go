package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/mutms/mpd-virt/go/internal/ca"
	"github.com/mutms/mpd-virt/go/internal/paths"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/sshconfig"
	"github.com/mutms/mpd-virt/go/internal/vm"
	"github.com/spf13/cobra"
)

// uninstallCmd removes mpd-virt from this Mac: it stops every VM (keeping its
// container) and wipes mpd-virt's host state (~/.mpd-virt and the ssh-config
// block). Two things are KEPT: the root CA, so a later install reuses the
// trust anchor instead of one to trust again, and the developer's own vm.env,
// which mpd-virt never wrote and cannot reproduce. The CA's Keychain entry is
// reported, not removed.
func uninstallCmd() *cobra.Command {
	var assumeYes bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove mpd-virt from this Mac: stop VMs (keep them) + wipe host state (keep the root CA + your vm.env)",
		Long: "Stops every VM without deleting its container, then wipes mpd-virt's\n" +
			"host state under ~/.mpd-virt/ and the ~/.ssh/config block.\n\n" +
			"The root CA is KEPT (~/.mpd-virt/conf/caroot) so a later install\n" +
			"reuses it with no re-trust, and so is your own vm.env — this tool\n" +
			"never wrote it and cannot reproduce it. Keychain trust is reported\n" +
			"as a follow-up. Requires typing 'uninstall' to confirm, or --yes.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			entries, err := registry.List()
			if err != nil {
				return err
			}
			fmt.Printf("uninstall mpd-virt — stops %d VM (kept, not deleted), then wipes ~/.mpd-virt (keeping the root CA and your vm.env) and the ssh-config blocks.\n", len(entries))
			if !assumeYes && !confirmWord("uninstall") {
				fmt.Println("aborted — nothing changed")
				return nil
			}

			// 1. Stop every VM (keep them) and strip the ssh-config block.
			//    Best-effort per VM — one failure must not strand the rest.
			for _, e := range entries {
				t := vmTarget(e.ID, e.IP)
				vm.Stop(cmd.Context(), cmd.OutOrStdout(), e.ID, &t)
			}
			_ = sshconfig.Strip()
			pass(fmt.Sprintf("stopped %d VM; ssh-config block removed", len(entries)))

			// 2. Wipe ~/.mpd-virt EXCEPT the root CA (conf/caroot) and
			//    the dev's own vm.env.
			if err := wipeHostStateKeepingOwn(); err != nil {
				return err
			}
			pass("removed " + paths.Root() + " (kept the root CA and your vm.env)")

			// 3. Report what was kept and the follow-ups this tool won't do for you.
			fmt.Print("\nmpd-virt host state removed. Finish up:\n")
			if _, err := os.Stat(ca.RootCertPath()); err == nil {
				fmt.Printf("  • Root CA kept at %s — a later install reuses this trust\n"+
					"    anchor (no re-trust). Delete it by hand only if you want a fresh CA.\n",
					paths.CARoot())
			} else {
				fmt.Printf("  • No root CA on disk (none was ever generated).\n")
			}
			reportCATrustStore(cmd.Context())
			fmt.Print("  • the binary:  rm ~/.local/bin/mpd-virt   (or `make uninstall`)\n\n" +
				"The VMs are stopped, not deleted — `container delete mpd-<NNN>` each.\n")
			return nil
		},
	}
	cmd.Flags().BoolVar(&assumeYes, "yes", false, "skip the typed confirmation")
	return cmd
}

// wipeHostStateKeepingOwn removes everything under ~/.mpd-virt except the
// root CA directory (conf/caroot) and the dev's own vm.env.
// Keeping caroot is what lets a later install reuse the same trust anchor;
// keeping the env files is because mpd-virt never wrote them and cannot
// reproduce them. A missing ~/.mpd-virt is a no-op.
//
// assets/ is NOT kept, and that is the older decision this one sits beside:
// a copy of it exists on every VM that was ever started, so it survives
// elsewhere. The env files have no such copy worth trusting — the in-VM ones
// are overwritten by whatever these files said last.
func wipeHostStateKeepingOwn() error {
	root := paths.Root()
	top, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read %s: %w", root, err)
	}
	confName := filepath.Base(paths.Conf()) // "conf"
	caName := filepath.Base(paths.CARoot()) // "caroot"
	keepEnv := map[string]bool{
		filepath.Base(paths.VMEnv()): true, // "vm.env"
	}
	for _, e := range top {
		if keepEnv[e.Name()] {
			continue
		}
		if e.Name() == confName {
			// Inside conf, drop everything but caroot.
			confEntries, err := os.ReadDir(paths.Conf())
			if err != nil {
				return fmt.Errorf("read %s: %w", paths.Conf(), err)
			}
			for _, ce := range confEntries {
				if ce.Name() == caName {
					continue
				}
				p := filepath.Join(paths.Conf(), ce.Name())
				if err := os.RemoveAll(p); err != nil {
					return fmt.Errorf("remove %s: %w", p, err)
				}
			}
			continue
		}
		p := filepath.Join(root, e.Name())
		if err := os.RemoveAll(p); err != nil {
			return fmt.Errorf("remove %s: %w", p, err)
		}
	}
	return nil
}
