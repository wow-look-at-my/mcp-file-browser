// fanotify.go holds fanotify.

package watch

import (
	"fmt"
	"os"
	"slices"
	"sync"

	"golang.org/x/sys/unix"
)

const (
	changeMask = entryMask | unix.FAN_MODIFY | unix.FAN_CLOSE_WRITE | unix.FAN_ONDIR
	readSize   = 256 << 10
	// maxPending bounds the entries that wait for a Take. More counts as lost events.
	maxPending = 1 << 20
)

// fanotify is the Linux watcher. One mark covers a whole filesystem.
type fanotify struct {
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
	places []place
	reader *reader // who gets the paths
}

// openFanotify creates the group and starts to queue events.
func openFanotify(r *reader) (*fanotify, error) {
	// The unlimited queue needs root, as the marks do. So this call fails without it.
	const flags, files = unix.FAN_CLASS_NOTIF | unix.FAN_UNLIMITED_QUEUE | unix.FAN_CLOEXEC | unix.FAN_NONBLOCK | unix.FAN_REPORT_DFID_NAME, unix.O_RDONLY | unix.O_LARGEFILE | unix.O_CLOEXEC
	fd, err := unix.FanotifyInit(flags, files)
	if err != nil {
		return nil, fmt.Errorf("fanotify_init: %w", err)
	}
	stop, stopW, err := os.Pipe()
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	w := &fanotify{
		fd: fd, stop: stop, stopW: stopW,
		done:    make(chan struct{}),
		signal:  make(chan struct{}, 1),
		buf:     make([]byte, readSize),
		pending: map[string]map[string]bool{},
		reader:  r,
	}
	go w.loop()
	return w, nil
}

// Close stops the watcher and frees every mark.
func (w *fanotify) Close() {
	w.stopW.Close()
	<-w.done
	w.stop.Close()
	w.mu.Lock()
	defer w.mu.Unlock()
	unix.Close(w.fd)
	w.fd = -1
}

// Signal receives a value after new changes arrive.
func (w *fanotify) Signal() <-chan struct{} { return w.signal }

// loop keeps the kernel queue short. The queue drops events when it is full.
func (w *fanotify) loop() {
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

func (w *fanotify) notify() {
	select {
	case w.signal <- struct{}{}:
	default:
	}
}

// drain moves the kernel queue into pending.
func (w *fanotify) drain() {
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

func (w *fanotify) record(e event) {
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

func (w *fanotify) reset() {
	w.pending, w.count = map[string]map[string]bool{}, 0
}

// Take returns every change that the kernel saw before the call.
func (w *fanotify) Take() Changes {
	w.mu.Lock()
	w.drain()
	pending, lost := w.pending, w.lost
	w.reset()
	w.lost = false
	w.mu.Unlock()
	return w.translate(pending, lost)
}

