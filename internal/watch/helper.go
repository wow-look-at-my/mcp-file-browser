// helper.go holds protocol.

package watch

import (
	"bufio"
	"encoding/binary"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The helper is the only part that runs as root on Linux.

// protocol changes with every change to the messages below.
const protocol = 1

const (
	opMark = 'm' // followed by a path
	opTake = 't'
)

// maxPath is PATH_MAX of the kernel.
const maxPath = 4096

// reply answers one request. The first one has only the protocol. One with
// Signal answers nothing: it says that a take will find something.
type reply struct {
	Protocol int
	Signal   bool
	Err      string
	Changes  Changes
}

// RunHelper serves the socket on stdin until the other side closes it.
func RunHelper() error {
	r, err := peer(0)
	if err != nil {
		return err
	}
	// sudo names the user that the administrator allowed. Nobody else gets paths.
	if os.Getenv("SUDO_UID") != strconv.Itoa(r.uid) {
		return errors.New("start this through sudo, from the user that gets the changes")
	}
	return serve(os.Stdin, r)
}

// peer asks the kernel who made the socket.
func peer(fd int) (*reader, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return nil, fmt.Errorf("stdin must be the socket of the server: %w", err)
	}
	groups := make([]uint32, 1<<16) // NGROUPS_MAX of the kernel
	size := uint32(4 * len(groups))
	_, _, errno := unix.Syscall6(unix.SYS_GETSOCKOPT, uintptr(fd), unix.SOL_SOCKET, unix.SO_PEERGROUPS,
		uintptr(unsafe.Pointer(&groups[0])), uintptr(unsafe.Pointer(&size)), 0)
	if errno != 0 {
		return nil, fmt.Errorf("read the groups of the server: %w", errno)
	}
	return &reader{uid: int(cred.Uid), gid: int(cred.Gid), groups: groups[:size/4]}, nil
}

// become gives this thread the groups of the reader. The thread must end with
// the goroutine, because nothing takes them off again.
func (r *reader) become() error {
	runtime.LockOSThread()
	groups := make([]int, len(r.groups))
	for i, g := range r.groups {
		groups[i] = int(g)
	}
	if err := unix.Setgroups(groups); err != nil {
		return fmt.Errorf("setgroups: %w", err)
	}
	return unix.Setfsgid(r.gid)
}

func serve(conn io.ReadWriter, r *reader) error {
	done := make(chan error, 1)
	go func() { done <- r.serve(conn) }()
	return <-done
}

func (r *reader) serve(conn io.ReadWriter) error {
	if err := r.become(); err != nil {
		return err
	}
	w, err := openFanotify(r)
	if err != nil {
		return err
	}
	defer w.Close()
	return answer(conn, w, func(path string) error { return r.mark(w, path) })
}

// answer handles the requests on conn until the other side hangs up.
func answer(conn io.ReadWriter, w Watcher, mark func(path string) error) error {
	var mu sync.Mutex
	enc := gob.NewEncoder(conn)
	send := func(m reply) error {
		mu.Lock()
		defer mu.Unlock()
		return enc.Encode(m)
	}
	if err := send(reply{Protocol: protocol}); err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case <-done:
				return
			case <-w.Signal():
				_ = send(reply{Signal: true}) // The read below sees a dead connection.
			}
		}
	}()

	in := bufio.NewReader(conn)
	for {
		op, path, err := readRequest(in)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		var m reply
		switch op {
		case opTake:
			m.Changes = w.Take()
		case opMark:
			if err := mark(path); err != nil {
				m.Err = err.Error()
			}
		default:
			return fmt.Errorf("unknown request %q", op)
		}
		if err := send(m); err != nil {
			return err
		}
	}
}

// mark refuses a filesystem that the reader could not index anyway.
func (r *reader) mark(w *fanotify, path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("the path is not absolute")
	}
	var st unix.Stat_t
	if err := r.stat(path, &st); err != nil {
		return err
	}
	return w.MarkFilesystem(path)
}

func writeRequest(w io.Writer, op byte, path string) error {
	b := binary.LittleEndian.AppendUint16([]byte{op}, uint16(len(path)))
	_, err := w.Write(append(b, path...))
	return err
}

func readRequest(r io.Reader) (op byte, path string, err error) {
	var head [3]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return 0, "", err
	}
	n := binary.LittleEndian.Uint16(head[1:])
	if n > maxPath {
		return 0, "", errors.New("the path is too long")
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return 0, "", err
	}
	return head[0], string(b), nil
}
