package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/Torwalt/ploopy/internal/harness/claude"
)

// hookCommand is documented for discoverability; it is dispatched before
// cobra runs so it needs no repository.
func hookCommand() *cobra.Command {
	return &cobra.Command{
		Use:    "hook",
		Short:  "native lifecycle hook: relay an event to this session's collector",
		Hidden: true,
		RunE: func(*cobra.Command, []string) error {
			os.Exit(runHook())
			return nil
		},
	}
}

// runHook forwards one native hook event. A collector that is gone or a
// malformed event must not disturb the session, so every outcome is silent.
func runHook() int {
	endpoint := os.Getenv(claude.HookEndpointEnv)
	token := os.Getenv(claude.HookTokenEnv)
	if endpoint == "" || token == "" {
		return 0
	}
	_ = claude.ForwardHook(endpoint, token, os.Stdin)
	return 0
}
