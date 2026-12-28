package cli

import (
	"context"
	"errors"
	"io"
	"runtime"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/wow-look-at-my/mcp-file-browser/internal/engine"
	"github.com/wow-look-at-my/mcp-file-browser/internal/server"
)

func newEngine() (*engine.Engine, error) {
	if options.Workers <= 0 {
		options.Workers = ioFactor * runtime.NumCPU()
	}
	return engine.New(options)
}

var serveCmd = &cobra.Command{
	Use:   "serve",
	Short: "Run the MCP server on stdin and stdout",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		e, err := newEngine()
		if err != nil {
			return err
		}
		defer e.Close()
		err = server.New(e, version()).Run(cmd.Context(), &mcp.StdioTransport{})
		if errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	},
}

func init() {
	// Many clients end a tool call after a minute.
	serveCmd.Flags().DurationVar(&options.MaxWait, "max-wait", 45*time.Second, "longest wait of one call for the first scan (0 waits until the end)")
	rootCmd.AddCommand(serveCmd)
}
