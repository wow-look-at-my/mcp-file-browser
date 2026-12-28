// resolver.go holds place.

package watch

import (
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// place is one mount of a watched filesystem.
type place struct {
	path   string
	mount  [2]int32 // the fsid at path. A subvolume has one of its own.
	events [2]int32 // the fsid that the events carry
}

// resolver turns handles into paths, for one Take.
type resolver struct {
	places []place
	open   map[string]int
	reader *reader
}

func (r *resolver) close() {
	for _, fd := range r.open {
		if fd >= 0 {
			unix.Close(fd)
		}
	}
}

// at opens the mount point of p, unless something else is mounted there now.
func (r *resolver) at(p place) int {
	if fd, ok := r.open[p.path]; ok {
		return fd
	}
	r.open[p.path] = -1
	// open_by_handle_at refuses a descriptor that O_PATH made.
	fd, err := unix.Open(p.path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return -1
	}
	var st unix.Statfs_t
	if unix.Fstatfs(fd, &st) != nil || st.Fsid.Val != p.mount {
		unix.Close(fd)
		return -1
	}
	r.open[p.path] = fd
	return fd
}

// resolve returns every path of the directory that the reader may list. There
// is none for a deleted directory. An event in its parent covers it.
func (r *resolver) resolve(key string) []string {
	fsid, handle := splitKey(key)
	var paths []string
	for _, p := range r.places {
		if p.events != fsid {
			continue
		}
		mount := r.at(p)
		if mount < 0 {
			continue
		}
		fd, err := unix.OpenByHandleAt(mount, handle, unix.O_PATH|unix.O_CLOEXEC)
		if err != nil {
			continue
		}
		if path, ok := r.reader.path(fd); ok {
			paths = append(paths, path)
		}
		unix.Close(fd)
	}
	return paths
}

// reader is the user that gets the paths. Its methods must run on the thread
// that become locked. A nil reader is root, who may see everything.
type reader struct {
	uid, gid int
	groups   []uint32
}

// path returns the path of the directory at fd. The kernel gives a wrong one
// for a directory outside of the mount, so the path must lead back to fd.
func (r *reader) path(fd int) (string, bool) {
	path, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
	if err != nil {
		return "", false
	}
	var want, got unix.Stat_t
	if unix.Fstat(fd, &want) != nil || r.stat(path, &got) != nil {
		return "", false
	}
	return path, want.Dev == got.Dev && want.Ino == got.Ino
}

// stat works only for a directory that the reader can list.
func (r *reader) stat(path string, st *unix.Stat_t) error {
	if r != nil {
		// The kernel takes the file capabilities of root away with the user ID, and gives them back with it.
		r.setUser(r.uid)
		defer r.setUser(0)
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return unix.Fstat(fd, st)
}

// setUser must not fail: the process would go on with the rights of root.
func (r *reader) setUser(uid int) {
	if _, err := unix.SetfsuidRetUid(uid); err != nil {
		panic(err)
	}
	if now, err := unix.SetfsuidRetUid(-1); err != nil || now != uid {
		panic("the kernel refused to change the user for file access")
	}
}
