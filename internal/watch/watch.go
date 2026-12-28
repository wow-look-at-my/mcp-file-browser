// Package watch reports which directory entries changed, through one Linux
// fanotify group. A filesystem mark covers a whole filesystem and needs root.
// Without root, each directory gets a mark of its own.
//
// An event only says that an entry is dirty. The kernel merges events and
// drops their order, so the reader must lstat the entry.
package watch

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

const (
	changeMask = entryMask | unix.FAN_MODIFY | unix.FAN_CLOSE_WRITE | unix.FAN_ONDIR
	readSize   = 256 << 10
	// maxPending bounds the entries that wait for a Take. More counts as lost events.
	maxPending = 1 << 20
)

// ErrLimit means that the user has no fanotify marks left.
var ErrLimit = errors.New("the limit in /proc/sys/fs/fanotify/max_user_marks is reached")

// Changes is what happened since the last Take.
type Changes struct {
	// Dirs maps a directory to its dirty entry names. A true value means that the entry is a directory that came or went.
	Dirs map[Dir]map[string]bool
	// Lost is true when events are missing and only a new scan helps.
	Lost bool
}

// Dir names a changed directory. Exactly one field is set.
type Dir struct {
	Path string
	Mark string
}

// Watcher owns the fanotify group. All methods are safe for concurrent use.
type Watcher struct {
	fd     int
	stop   *os.File // the read end closes the loop when the write end closes
	stopW  *os.File
	done   chan struct{}
	signal chan struct{}

	mu      sync.Mutex // guards the fields below and every read of fd
	buf     []byte
	pending map[string]map[string]bool
	count   int
	lost    bool

	markMu sync.Mutex
	wide   map[uint64]bool     // devices under a filesystem mark
	fsids  map[uint64][2]int32 // by device
	paths  map[[2]int32]string // a path on each widely marked filesystem
	failed bool                // the mark limit is reached
}

// Open creates the group and starts to queue events.
func Open() (*Watcher, error) {
	const flags, files = unix.FAN_CLASS_NOTIF | unix.FAN_CLOEXEC | unix.FAN_NONBLOCK | unix.FAN_REPORT_DFID_NAME, unix.O_RDONLY | unix.O_LARGEFILE | unix.O_CLOEXEC
	fd, err := unix.FanotifyInit(flags|unix.FAN_UNLIMITED_MARKS, files)
	if err == unix.EPERM {
		fd, err = unix.FanotifyInit(flags, files) // Only root has no mark limit.
	}
	if err != nil {
		return nil, fmt.Errorf("fanotify_init: %w", err)
	}
	stop, stopW, err := os.Pipe()
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	w := &Watcher{
		fd: fd, stop: stop, stopW: stopW,
		done:    make(chan struct{}),
		signal:  make(chan struct{}, 1),
		buf:     make([]byte, readSize),
		pending: map[string]map[string]bool{},
		wide:    map[uint64]bool{},
		fsids:   map[uint64][2]int32{},
		paths:   map[[2]int32]string{},
	}
	go w.loop()
	return w, nil
}

// Close stops the watcher and frees every mark.
func (w *Watcher) Close() {
	w.stopW.Close()
	<-w.done
	w.stop.Close()
	w.mu.Lock()
	defer w.mu.Unlock()
	unix.Close(w.fd)
	w.fd = -1
}

// Signal receives a value after new changes arrive.
func (w *Watcher) Signal() <-chan struct{} { return w.signal }

// loop keeps the kernel queue short. The queue drops events when it is full.
func (w *Watcher) loop() {
	defer close(w.done)
	fds := []unix.PollFd{{Fd: int32(w.fd), Events: unix.POLLIN}, {Fd: int32(w.stop.Fd()), Events: unix.POLLIN}}
	for {
		if _, err := unix.Poll(fds, -1); err != nil && err != unix.EINTR {
			w.mu.Lock()
			w.lost = true
			w.mu.Unlock()
			w.notify()
			return
		}
		if fds[1].Revents != 0 {
			return
		}
		w.mu.Lock()
		w.drain()
		w.mu.Unlock()
		w.notify()
	}
}

func (w *Watcher) notify() {
	select {
	case w.signal <- struct{}{}:
	default:
	}
}

// drain moves the kernel queue into pending.
func (w *Watcher) drain() {
	for w.fd >= 0 {
		n, err := unix.Read(w.fd, w.buf)
		if err == unix.EINTR {
			continue
		}
		if err != nil && err != unix.EAGAIN {
			w.lost = true
		}
		if err != nil || n <= 0 {
			return
		}
		if parse(w.buf[:n], w.record) {
			w.lost = true
		}
	}
}

func (w *Watcher) record(e event) {
	names := w.pending[e.key]
	if names == nil {
		names = map[string]bool{}
		w.pending[e.key] = names
	}
	before, known := names[e.name]
	if !known {
		w.count++
	}
	names[e.name] = before || e.entry
	if w.count > maxPending {
		w.lost = true
		w.reset()
	}
}

func (w *Watcher) reset() {
	w.pending, w.count = map[string]map[string]bool{}, 0
}

// Take returns every change that the kernel saw before the call.
func (w *Watcher) Take() Changes {
	w.mu.Lock()
	w.drain()
	pending, lost := w.pending, w.lost
	w.reset()
	w.lost = false
	w.mu.Unlock()

	c := Changes{Dirs: make(map[Dir]map[string]bool, len(pending)), Lost: lost}
	r := resolver{w: w, open: map[[2]int32]int{}}
	defer r.close()
	for key, names := range pending {
		dir, ok := r.resolve(key)
		if !ok {
			continue
		}
		have := c.Dirs[dir]
		if have == nil {
			c.Dirs[dir] = names
			continue
		}
		for n, entry := range names {
			have[n] = have[n] || entry
		}
	}
	return c
}

// resolver turns handles into paths.
type resolver struct {
	w    *Watcher
	open map[[2]int32]int
}

func (r *resolver) close() {
	for _, fd := range r.open {
		if fd >= 0 {
			unix.Close(fd)
		}
	}
}

func (r *resolver) mount(fsid [2]int32) int {
	if fd, ok := r.open[fsid]; ok {
		return fd
	}
	r.w.markMu.Lock()
	path, ok := r.w.paths[fsid]
	r.w.markMu.Unlock()
	fd := -1
	if ok {
		// open_by_handle_at refuses a descriptor that O_PATH made.
		if got, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0); err == nil {
			fd = got
		}
	}
	r.open[fsid] = fd
	return fd
}

// resolve answers false for a directory that is gone. An event in its parent
// covers it.
func (r *resolver) resolve(key string) (Dir, bool) {
	fsid, handle := splitKey(key)
	mount := r.mount(fsid)
	if mount < 0 {
		return Dir{Mark: key}, true
	}
	fd, err := unix.OpenByHandleAt(mount, handle, unix.O_PATH|unix.O_CLOEXEC)
	if err != nil {
		return Dir{}, false
	}
	defer unix.Close(fd)
	path, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
	if err != nil || strings.HasSuffix(path, " (deleted)") {
		return Dir{}, false
	}
	return Dir{Path: path}, true
}

func fsidOf(path string) ([2]int32, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return [2]int32{}, err
	}
	return st.Fsid.Val, nil
}

// MarkFilesystem watches the whole filesystem that holds path.
func (w *Watcher) MarkFilesystem(path string) error {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return err
	}
	fsid, err := fsidOf(path)
	if err != nil {
		return err
	}
	// Events carry handles, which only CAP_DAC_READ_SEARCH can open.
	if err := canOpenHandles(path); err != nil {
		return err
	}
	if err := unix.FanotifyMark(w.fd, unix.FAN_MARK_ADD|unix.FAN_MARK_FILESYSTEM, changeMask, unix.AT_FDCWD, path); err != nil {
		return fmt.Errorf("fanotify_mark filesystem %s: %w", path, err)
	}
	w.markMu.Lock()
	defer w.markMu.Unlock()
	w.wide[uint64(st.Dev)] = true
	w.paths[fsid] = path
	return nil
}

func canOpenHandles(path string) error {
	handle, _, err := unix.NameToHandleAt(unix.AT_FDCWD, path, 0)
	if err != nil {
		return fmt.Errorf("name_to_handle_at %s: %w", path, err)
	}
	mount, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer unix.Close(mount)
	fd, err := unix.OpenByHandleAt(mount, handle, unix.O_PATH|unix.O_CLOEXEC)
	if err != nil {
		return fmt.Errorf("open_by_handle_at %s: %w", path, err)
	}
	return unix.Close(fd)
}

// MarkDir watches the entries of one directory. The mark is empty when a
// filesystem mark covers the directory already.
//
// The caller must mark a directory before it reads the entries. A change in
// between is lost otherwise.
func (w *Watcher) MarkDir(path string, dev uint64) (mark string, err error) {
	w.markMu.Lock()
	wide := w.wide[dev]
	fsid, known := w.fsids[dev]
	w.markMu.Unlock()
	if wide {
		return "", nil
	}
	if !known {
		if fsid, err = fsidOf(path); err != nil {
			return "", err
		}
		w.markMu.Lock()
		w.fsids[dev] = fsid
		w.markMu.Unlock()
	}
	err = unix.FanotifyMark(w.fd, unix.FAN_MARK_ADD|unix.FAN_MARK_ONLYDIR|unix.FAN_MARK_DONT_FOLLOW, changeMask|unix.FAN_EVENT_ON_CHILD, unix.AT_FDCWD, path)
	if err == unix.ENOSPC {
		// Keep trying the others: the kernel accepts a directory that has a mark already.
		w.markMu.Lock()
		w.failed = true
		w.markMu.Unlock()
		return "", ErrLimit
	}
	if err != nil {
		return "", fmt.Errorf("fanotify_mark %s: %w", path, err)
	}
	handle, _, err := unix.NameToHandleAt(unix.AT_FDCWD, path, 0)
	if err != nil {
		return "", fmt.Errorf("name_to_handle_at %s: %w", path, err)
	}
	return makeKey(fsid, handle), nil
}

// LimitReached reports whether a mark failed for lack of quota.
func (w *Watcher) LimitReached() bool {
	w.markMu.Lock()
	defer w.markMu.Unlock()
	return w.failed
}
