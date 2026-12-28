// Package asroot runs single tests as root, for a user with sudo.
package asroot

import (
	"os"
	"os/exec"
	"runtime"
	"testing"
)

// Run reports whether the test can go on, because the process is root. For any
// other user it runs the same test again through sudo and passes its result on.
func Run(t *testing.T) bool {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("only Linux needs root")
	}
	if os.Geteuid() == 0 {
		return true
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("sudo", "-n", exe, "-test.v", "-test.run", "^"+t.Name()+"$").CombinedOutput()
	t.Logf("as root: %s", out)
	if err != nil {
		t.Fatal(err)
	}
	return false
}
