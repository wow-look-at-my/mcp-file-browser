// install.go holds installThroughSudo.

package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/wow-look-at-my/mcp-file-browser/internal/install"
	"github.com/wow-look-at-my/mcp-file-browser/internal/watch"
)

var removeHelper bool

var installCmd = &cobra.Command{
	Use:   "install",
	Short: "Set up the drive watcher on Linux (asks for the sudo password one time)",
	Long: `Linux lets only root watch a whole drive. This command puts a small helper at
` + watch.HelperPath + ` and lets you start it through sudo without a password.

The helper only reports which paths changed, and only in directories that you
can list. The server itself always runs with your own rights.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if runtime.GOOS != "linux" {
			fmt.Fprintln(cmd.OutOrStdout(), "Nothing to install: this system lets every user watch the drive.")
			return nil
		}
		if os.Geteuid() != 0 {
			return installThroughSudo(cmd)
		}
		uid, err := strconv.Atoi(os.Getenv("SUDO_UID"))
		if err != nil {
			return errors.New("run this as the user that runs the server, without sudo. It asks for the password")
		}
		if removeHelper {
			err = install.System.Remove(uid)
		} else if exe, exeErr := os.Executable(); exeErr != nil {
			err = exeErr
		} else {
			err = install.System.Install(exe, uid)
		}
		if err == nil {
			fmt.Fprintln(cmd.OutOrStdout(), "Done.")
		}
		return err
	},
}

// installThroughSudo runs this command again as root, from a copy that needs no loader.
func installThroughSudo(cmd *cobra.Command) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "mcp-file-browser-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	plain := filepath.Join(dir, "mcp-file-browser")
	if err := install.Native(exe, plain); err != nil {
		return err
	}
	sudo := exec.CommandContext(cmd.Context(), "sudo", plain, "install", "--remove="+strconv.FormatBool(removeHelper))
	sudo.Stdin, sudo.Stdout, sudo.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := sudo.Run(); err != nil || removeHelper {
		return err
	}
	w, err := watch.Open("/")
	if err != nil {
		return fmt.Errorf("the install went through, but the watcher does not start: %w", err)
	}
	w.Close()
	fmt.Fprintln(cmd.OutOrStdout(), "The drive watcher works.")
	return nil
}

var helperCmd = &cobra.Command{
	Use:    watch.HelperArg,
	Short:  "Watch drives for the server (sudo starts this)",
	Hidden: true,
	Args:   cobra.NoArgs,
	RunE:   func(*cobra.Command, []string) error { return watch.RunHelper() },
}

func init() {
	installCmd.Flags().BoolVar(&removeHelper, "remove", false, "take the helper and its sudo rule away again")
	rootCmd.AddCommand(installCmd, helperCmd)
}
