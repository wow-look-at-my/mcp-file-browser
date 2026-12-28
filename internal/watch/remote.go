// remote.go holds HelperPath.

package watch

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// HelperPath is where the install command puts the helper. Only root can write there.
const HelperPath = "/usr/lib/mcp-file-browser/watch"

// HelperArg is the only argument that sudo accepts for the helper.
const HelperArg = "watch-helper"

// ErrNotInstalled tells the user what to do. There is no lesser watcher to use instead.
var ErrNotInstalled = errors.New("the drive watcher is not installed. Linux lets only root watch a whole drive, so a small helper does that part. " +
	"The user must run this command one time in a terminal: mcp-file-browser install")

// HelperCommand starts the helper. Tests start their own.
var HelperCommand = []string{"sudo", "-n", HelperPath, HelperArg}

// helperTimeout bounds the start of the helper.
const helperTimeout = 10 * time.Second

func openLinux() (Watcher, error) {
	if os.Geteuid() == 0 {
		return openFanotify(nil)
	}
	if HelperCommand[2] == HelperPath {
		if _, err := os.Stat(HelperPath); err != nil {
			return nil, ErrNotInstalled
		}
	}
	return startHelper(HelperCommand)
}

// remote is the watcher in another process.
type remote struct {
	conn    io.ReadWriteCloser
	stop    func()
	closing chan struct{}
	signal  chan struct{}
	replies chan reply
	done    chan struct{} // closed when the helper is gone, after err is set
	err     error

	mu sync.Mutex // held for one request and its answer
}

func startHelper(command []string) (Watcher, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, fmt.Errorf("socketpair: %w", err)
	}
	unix.CloseOnExec(fds[0]) // The helper must not hold the end of the server.
	unix.CloseOnExec(fds[1])
	there := os.NewFile(uintptr(fds[1]), "helper")
	if err := unix.SetNonblock(fds[0], true); err != nil { // Close must end a Read.
		unix.Close(fds[0])
		there.Close()
		return nil, err
	}
	here := os.NewFile(uintptr(fds[0]), "helper")
	var stderr bytes.Buffer
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir = "/"
	cmd.Stdin, cmd.Stderr = there, &stderr
	err = cmd.Start()
	there.Close() // Only then does the end of the helper end the connection.
	if err != nil {
		here.Close()
		return nil, err
	}
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		_ = cmd.Wait() // The text on stderr says more than the exit code.
	}()
	w := newRemote(here, func() { <-exited })
	if err := w.hello(); err != nil {
		w.Close()
		if text := strings.TrimSpace(stderr.String()); text != "" {
			err = errors.New(text)
		}
		return nil, fmt.Errorf("start the drive watcher: %w. To install it again, run: mcp-file-browser install", err)
	}
	return w, nil
}

func newRemote(conn io.ReadWriteCloser, stop func()) *remote {
	w := &remote{conn: conn, stop: stop, closing: make(chan struct{}), signal: make(chan struct{}, 1), replies: make(chan reply), done: make(chan struct{})}
	go w.read()
	return w
}

func (w *remote) read() {
	defer func() {
		close(w.done)
		w.notify() // So that the index finds out before the next question.
	}()
	dec := gob.NewDecoder(w.conn)
	for {
		var m reply
		if err := dec.Decode(&m); err != nil {
			w.err = fmt.Errorf("the drive watcher stopped: %w", err)
			return
		}
		if m.Signal {
			w.notify()
			continue
		}
		select {
		case w.replies <- m:
		case <-w.closing:
		}
	}
}

func (w *remote) notify() {
	select {
	case w.signal <- struct{}{}:
	default:
	}
}

func (w *remote) hello() error {
	select {
	case m := <-w.replies:
		if m.Protocol != protocol {
			return errors.New("it is from another version")
		}
		return nil
	case <-w.done:
		return w.err
	case <-time.After(helperTimeout):
		return errors.New("it does not answer")
	}
}

func (w *remote) ask(op byte, path string) (reply, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := writeRequest(w.conn, op, path); err != nil {
		<-w.done // The read fails for the same reason.
		return reply{}, w.err
	}
	select {
	case m := <-w.replies:
		return m, nil
	case <-w.done:
		return reply{}, w.err
	}
}

func (w *remote) Signal() <-chan struct{} { return w.signal }

func (w *remote) Take() Changes {
	m, err := w.ask(opTake, "")
	if err != nil {
		return Changes{Err: err}
	}
	return m.Changes
}

func (w *remote) MarkFilesystem(path string) error {
	m, err := w.ask(opMark, path)
	if err != nil {
		return err
	}
	if m.Err != "" {
		return errors.New(m.Err)
	}
	return nil
}

// Close hangs up. The helper ends by itself then: this process may not stop it.
func (w *remote) Close() {
	close(w.closing)
	w.conn.Close()
	<-w.done
	w.stop()
}
