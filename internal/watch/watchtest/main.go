// Package watchtest lets the tests of a user without root use the real helper.
package watchtest

import (
	"fmt"
	"os"
	"testing"

	"github.com/wow-look-at-my/mcp-file-browser/internal/watch"
)

// Main runs the tests of a package. The test binary is its own helper, so
// nothing needs an install. The user needs sudo without a password.
func Main(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == watch.HelperArg {
		if err := watch.RunHelper(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	watch.HelperCommand = []string{"sudo", "-n", exe, watch.HelperArg}
	os.Exit(m.Run())
}
