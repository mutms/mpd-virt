//go:build !darwin

package cli

import (
	"context"
	"fmt"

	"github.com/mutms/mpd-virt/go/internal/ca"
)

// reportCATrustStore outside macOS: only the podman dev VM (dev/) builds
// mpd-virt there, and it has no Keychain to point at.
func reportCATrustStore(_ context.Context) {
	fmt.Printf("  • OS trust store: if you added the %q to it, remove it there "+
		"(not automated outside macOS).\n", ca.RootCommonName)
}
