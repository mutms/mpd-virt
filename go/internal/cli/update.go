package cli

import (
	"fmt"

	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/mutms/mpd-virt/go/internal/registry"
	"github.com/mutms/mpd-virt/go/internal/vmid"
	"github.com/spf13/cobra"
)

// updateCmd refreshes a VM over SSH: mpd's bootstrap step 20
// (apt dist-upgrade + the package set, so a stale VM converges), then mpd's own
// `--vm-upgrade` (git pull → rebuild → mudev + catalogues → re-run
// `mpd --vm-setup`), then verifies reachability. The update logic lives
// in mpd, so this stays a thin orchestration verb.
func updateCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "update <NNN>",
		Short: "Refresh a VM: OS packages, then mpd (pull + rebuild + vm-setup)",
		Long: "SSHes into the VM and runs mpd's bootstrap/20-install-software.sh\n" +
			"(apt dist-upgrade + every package mpd needs) followed by\n" +
			"`mpd --vm-upgrade` (pull, rebuild, re-run `mpd --vm-setup`) — then\n" +
			"verifies reachability.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := vmid.Parse(args[0])
			if err != nil {
				return err
			}
			e, err := registry.Load(id)
			if err != nil {
				return err
			}
			if err := gw.CheckRunning(cmd.Context()); err != nil {
				return err
			}
			if err := refuseLocked(cmd.Context(), id); err != nil {
				return err
			}
			t, err := vmTarget(cmd.Context(), id, e.IP)
			if err != nil {
				return err
			}
			// One classified check up front: a refused host key stops the
			// update with the remedy, before anything is pushed or run.
			if err := t.CheckReachable(cmd.Context()); err != nil {
				return err
			}

			syncAssets(cmd.Context(), t, id.String())
			syncInstallers(cmd.Context(), t, id.String())
			syncEnv(cmd.Context(), t, id.String())
			proxyCAOnStart(cmd.Context(), t, id)
			syncOCIMirror(cmd.Context(), t, id.String())
			syncAuthorizedKeys(cmd.Context(), t, e, id.String())

			fmt.Printf("update %s at %s\n", id.Name(), e.IP)
			if err := step(cmd.Context(), t, "20-install-software (OS upgrade + package set)",
				bootstrapStep("20-install-software.sh")); err != nil {
				return fmt.Errorf("%w — ssh in and re-run `%s` to see the full output", err, bootstrapStep("20-install-software.sh"))
			}
			if err := step(cmd.Context(), t, "mpd --vm-upgrade", "/opt/mpd/bin/mpd --vm-upgrade"); err != nil {
				return fmt.Errorf("%w — ssh in and re-run `mpd --vm-upgrade` to see the full output", err)
			}
			pass("update complete")

			if err := connectGW(cmd.Context(), t, id); err != nil {
				fmt.Printf("  ⚠ %v\n    run `mpd-virt start %s`\n", err, id.String())
			}
			verifyReachable(cmd.Context(), id)
			verifyTestSite(cmd.Context(), id)
			return nil
		},
	}
	return cmd
}
