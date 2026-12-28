// Command mcp-file-browser answers disk usage questions from a live in-memory index.
package main

import (
	"os"

	"github.com/wow-look-at-my/mcp-file-browser/internal/cli"
)

func main() {
	os.Exit(cli.Execute())
}
