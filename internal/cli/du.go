package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/wow-look-at-my/mcp-file-browser/internal/server"
)

var duArgs server.UsageArgs

var duCmd = &cobra.Command{
	Use:   "du [path]",
	Short: "Scan one time and print the disk usage of a directory",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 1 {
			duArgs.Path = args[0]
		}
		if len(args) == 1 && !cmd.Flags().Changed("root") {
			options.Root = args[0]
		}
		options.MaxWait = 0 // A person can watch and interrupt it.
		options.Once = true
		e, err := newEngine()
		if err != nil {
			return err
		}
		defer e.Close()
		text, err := (&server.Tools{Engine: e}).DiskUsage(cmd.Context(), duArgs, nil)
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(cmd.OutOrStdout(), text)
		return err
	},
}

func init() {
	f := duCmd.Flags()
	f.IntVar(&duArgs.Depth, "depth", 1, "levels to show")
	f.IntVar(&duArgs.Limit, "limit", 0, "most entries to show in each directory (0 uses the default of the tool)")
	f.StringVar(&duArgs.MinSize, "min-size", "", "hide smaller entries, such as 100M")
	f.StringVar(&duArgs.Sort, "sort", "", "disk, apparent or files")
	rootCmd.AddCommand(duCmd)
}
