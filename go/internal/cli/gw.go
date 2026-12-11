package cli

import (
	"fmt"

	"github.com/mutms/mpd-virt/go/internal/exec"
	"github.com/mutms/mpd-virt/go/internal/gw"
	"github.com/spf13/cobra"
)

// gwCmd passes its arguments to the gw command inside mpd-gw, so nobody has
// to remember `container exec mpd-gw gw …`. gw prints its own usage.
func gwCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "gw [command…]",
		Short: "Run a gateway command, e.g. `mpd-virt gw server add git.mpd.test 10.1.10.101`",
		Long: "Runs gw inside the mpd-gw container. Commands:\n\n" +
			"  server add NAME IP    answer NAME (under mpd.test) with IP, e.g. a LAN git server\n" +
			"  server remove NAME\n" +
			"  server list\n" +
			"  peer list             VMs registered with gw\n" +
			"  status                NNN [peer] [locked] [proxied], one line per VM\n" +
			"  log NNN               a VM's event log (also `mpd-virt log NNN`)\n" +
			"  pubkey, version",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
				return cmd.Help()
			}
			if err := gw.CheckRunning(cmd.Context()); err != nil {
				return err
			}
			code, err := exec.Run(cmd.Context(), exec.Cmd{
				Name: "container",
				Args: append([]string{"exec", gw.Name, "gw"}, args...),
			})
			if err != nil {
				return err
			}
			if code != 0 {
				return fmt.Errorf("gw exited %d", code)
			}
			return nil
		},
	}
}
