// install.go holds Place.

package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"

	"github.com/wow-look-at-my/mcp-file-browser/internal/watch"
)

// Place says where the parts go.
type Place struct {
	Helper  string // the program that sudo starts
	Sudoers string // a directory of rules, one file for each user
}

// System is where sudo and the server look.
var System = Place{Helper: watch.HelperPath, Sudoers: "/etc/sudoers.d"}

// Rule lets one user start the helper with its one argument, and nothing else.
func (p Place) Rule(uid int) string {
	return fmt.Sprintf("# The drive watcher of mcp-file-browser. It only reports which paths changed.\n#%d ALL=(root) NOPASSWD: %s %s\n", uid, p.Helper, watch.HelperArg)
}

func (p Place) ruleFile(uid int) string {
	return filepath.Join(p.Sudoers, "mcp-file-browser-"+strconv.Itoa(uid))
}

// Install copies src to the helper's place and allows uid to start it.
func (p Place) Install(src string, uid int) error {
	dir := filepath.Dir(p.Helper)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o755); err != nil { // The umask can make it private.
		return err
	}
	if err := onlyRootWrites(dir); err != nil {
		return err
	}
	return p.put(src, uid)
}

func (p Place) put(src string, uid int) error {
	next := p.Helper + ".new"
	if err := os.Remove(next); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := Native(src, next); err != nil {
		return err
	}
	if err := os.Rename(next, p.Helper); err != nil {
		return err
	}
	return p.allow(uid)
}

func (p Place) allow(uid int) error {
	next := p.ruleFile(uid) + ".new" // The dot makes sudo ignore it.
	if err := os.Remove(next); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.WriteFile(next, []byte(p.Rule(uid)), 0o440); err != nil {
		return err
	}
	defer os.Remove(next) // It is gone already after a rename.
	// One bad file in the directory can lock everybody out of sudo.
	if out, err := exec.Command("visudo", "-c", "-f", next).CombinedOutput(); err != nil {
		return fmt.Errorf("visudo refused the rule: %w: %s", err, out)
	}
	return os.Rename(next, p.ruleFile(uid))
}

// Remove takes the rule of uid away. The helper goes with the last rule.
func (p Place) Remove(uid int) error {
	if err := os.Remove(p.ruleFile(uid)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	rules, err := filepath.Glob(filepath.Join(p.Sudoers, "mcp-file-browser-*"))
	if err != nil || len(rules) > 0 {
		return err
	}
	if err := os.Remove(p.Helper); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Remove(filepath.Dir(p.Helper)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// onlyRootWrites fails when another user can replace dir or something above it.
// That user would become root through the helper.
func onlyRootWrites(dir string) error {
	for {
		var st unix.Stat_t
		if err := unix.Lstat(dir, &st); err != nil {
			return &fs.PathError{Op: "lstat", Path: dir, Err: err}
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != 0 || st.Mode&0o022 != 0 {
			return fmt.Errorf("%s must be a directory that only root can write", dir)
		}
		if dir == "/" {
			return nil
		}
		dir = filepath.Dir(dir)
	}
}
