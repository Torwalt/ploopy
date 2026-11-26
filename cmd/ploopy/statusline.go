package main

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/Torwalt/ploopy/internal/harness/claude"
)

// statuslineCommand is documented for discoverability; it is dispatched before
// cobra runs so it needs no repository.
func statuslineCommand() *cobra.Command {
	return &cobra.Command{
		Use:    "statusline",
		Short:  "native status line: relay usage to this session's collector",
		Hidden: true,
		RunE: func(*cobra.Command, []string) error {
			os.Exit(runStatusline())
			return nil
		},
	}
}

// runStatusline forwards one native status line observation and then renders
// the author's own line. A collector that is gone must not disturb the session.
func runStatusline() int {
	if err := claude.RunStatusline(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ploopy statusline:", err)
	}
	return 0
}
