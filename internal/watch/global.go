// global.go holds translate.

package watch

import (
	"fmt"
	"slices"

	"golang.org/x/sys/unix"

	"github.com/wow-look-at-my/mcp-file-browser/internal/mounts"
)

// translate turns what the kernel reported into paths.
func (w *fanotify) translate(pending map[string]map[string]bool, lost bool) Changes {
	c := Changes{Dirs: make(map[string]map[string]bool, len(pending)), Lost: lost}
	w.markMu.Lock()
	r := resolver{places: slices.Clone(w.places), open: map[string]int{}, reader: w.reader}
	w.markMu.Unlock()
	defer r.close()
	for key, names := range pending {
		for _, dir := range r.resolve(key) {
			have := c.Dirs[dir]
			if have == nil {
				have = make(map[string]bool, len(names))
				c.Dirs[dir] = have
			}
			for n, entry := range names {
				have[n] = have[n] || entry
			}
		}
	}
	return c
}

// MarkFilesystem watches the whole filesystem that holds path.
func (w *fanotify) MarkFilesystem(path string) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	p := place{path: path}
	if p.mount, err = fsidAt(fd); err != nil {
		return err
	}
	if err := canOpenHandles(fd); err != nil {
		return err
	}
	p.events = p.mount
	if err = w.mark(fd); err == unix.EXDEV {
		p.events, err = w.markAbove(path)
	}
	if err != nil {
		return fmt.Errorf("fanotify_mark: %w", err)
	}
	w.markMu.Lock()
	defer w.markMu.Unlock()
	w.places = append(slices.DeleteFunc(w.places, func(old place) bool { return old.path == path }), p)
	return nil
}

func fsidAt(fd int) ([2]int32, error) {
	var st unix.Statfs_t
	err := unix.Fstatfs(fd, &st)
	return st.Fsid.Val, err
}

func (w *fanotify) mark(fd int) error {
	return unix.FanotifyMark(w.fd, unix.FAN_MARK_ADD|unix.FAN_MARK_FILESYSTEM, changeMask, fd, ".")
}

// markAbove marks a btrfs filesystem that is mounted by a subvolume. The kernel
// takes the mark only through the top volume. No path leads there, so this
// function makes a mount that nobody else can see, for as long as the call takes.
func (w *fanotify) markAbove(path string) ([2]int32, error) {
	table, err := mounts.Read()
	if err != nil {
		return [2]int32{}, err
	}
	m, _ := table.At(path)
	if m.Type != "btrfs" {
		return [2]int32{}, unix.EXDEV
	}
	fd, err := topVolume(m.Source, false)
	if err == unix.EBUSY {
		fd, err = topVolume(m.Source, true) // Both mounts must agree on read-only.
	}
	if err != nil {
		return [2]int32{}, fmt.Errorf("open the top volume of %s: %w", m.Source, err)
	}
	defer unix.Close(fd)
	if err := w.mark(fd); err != nil {
		return [2]int32{}, err
	}
	return fsidAt(fd)
}

func topVolume(source string, readOnly bool) (int, error) {
	fs, err := unix.Fsopen("btrfs", unix.FSOPEN_CLOEXEC)
	if err != nil {
		return -1, err
	}
	defer unix.Close(fs)
	if err := unix.FsconfigSetString(fs, "source", source); err != nil {
		return -1, err
	}
	if err := unix.FsconfigSetString(fs, "subvolid", "5"); err != nil {
		return -1, err
	}
	if readOnly {
		if err := unix.FsconfigSetFlag(fs, "ro"); err != nil {
			return -1, err
		}
	}
	if err := unix.FsconfigCreate(fs); err != nil {
		return -1, err
	}
	return unix.Fsmount(fs, unix.FSMOUNT_CLOEXEC, unix.MOUNT_ATTR_NOSUID|unix.MOUNT_ATTR_NODEV|unix.MOUNT_ATTR_NOEXEC)
}

// canOpenHandles finds out early whether the events of this filesystem can be read.
func canOpenHandles(dir int) error {
	handle, _, err := unix.NameToHandleAt(dir, ".", 0)
	if err != nil {
		return fmt.Errorf("name_to_handle_at: %w", err)
	}
	fd, err := unix.OpenByHandleAt(dir, handle, unix.O_PATH|unix.O_CLOEXEC)
	if err != nil {
		return fmt.Errorf("open_by_handle_at: %w", err)
	}
	return unix.Close(fd)
}
