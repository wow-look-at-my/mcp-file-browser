// Package cli holds the commands.
package cli

import (
	"context"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/wow-look-at-my/mcp-file-browser/internal/engine"
)

// ioFactor makes more threads than CPUs, because a cold scan waits for the drive.
const ioFactor = 4

var options engine.Options

var rootCmd = &cobra.Command{
	Use:           "mcp-file-browser",
	Short:         "Disk usage of the whole drive for an AI, from a live in-memory index",
	SilenceUsage:  true,
	SilenceErrors: false,
}

func init() {
	f := rootCmd.PersistentFlags()
	f.StringVar(&options.Root, "root", "/", "directory to index")
	f.StringArrayVar(&options.Excludes, "exclude", nil, "glob pattern to leave out: a base name, or a full path when it holds a slash (repeatable)")
	f.IntVar(&options.Workers, "workers", 0, "scan threads (0 picks a number from the CPU count)")
	f.DurationVar(&options.TTL, "ttl", 15*time.Minute, "how long the index stays in memory after the last query")
	f.DurationVar(&options.Refresh, "refresh", time.Minute, "least time between scans for directories that cannot be watched")
	f.BoolVar(&options.PerDirectory, "per-directory", false, "watch each directory by itself, as without root")
}

func version() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		return info.Main.Version
	}
	return "unknown"
}

// Execute runs the command line and returns the exit code.
func Execute() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rootCmd.Version = version()
	if err := rootCmd.ExecuteContext(ctx); err != nil {
		return 1
	}
	return 0
}
