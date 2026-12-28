// fsevents.go holds fseLost.

package watch

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Flags from FSEvents.h.
const (
	fseLost    = 0x1 | 0x2 | 0x4 // scan the subdirectories; dropped in user space; dropped in the kernel
	fseWrapped = 0x8
	fseEntry   = 0x100 | 0x200 | 0x800 // created, removed, renamed
	fseIsDir   = 0x20000
)

const (
	// cookieWait bounds how long Take waits for the events before it.
	cookieWait = time.Second
	// repeatAfter covers an event that XNU drops because it equals the last one for the file, less than a second earlier.
	repeatAfter = 1100 * time.Millisecond
	// dataVolume is where macOS keeps the writable part of /.
	dataVolume = "/System/Volumes/Data"
	// fseHeader is the id, the flags and the length of the path.
	fseHeader = 16
)

// fsevents watches a directory and everything below it on macOS. The system
// reports a write when the file closes.
type fsevents struct {
	stream  func() // stops the stream
	in, out *os.File
	done    chan struct{}
	signal  chan struct{}
	temp    string

	mu      sync.Mutex
	pending map[Dir]map[string]bool
	lost    bool
	cookies map[string]chan struct{}
	next    int
	repeat  *time.Timer
	recent  map[string]bool
}

func openFSEvents(root string) (Watcher, error) {
	temp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return nil, err
	}
	in, out, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stop, err := startStream([2]string{root, temp}, int(out.Fd()))
	if err != nil {
		in.Close()
		out.Close()
		return nil, fmt.Errorf("FSEvents: %w", err)
	}
	w := newFSEvents(temp)
	w.stream, w.in, w.out = stop, in, out
	go func() {
		defer close(w.done)
		w.read(in)
	}()
	return w, nil
}

func newFSEvents(temp string) *fsevents {
	return &fsevents{
		done:    make(chan struct{}),
		signal:  make(chan struct{}, 1),
		temp:    temp,
		pending: map[Dir]map[string]bool{},
		cookies: map[string]chan struct{}{},
		recent:  map[string]bool{},
	}
}

func (w *fsevents) Close() {
	w.stream()
	w.out.Close()
	<-w.done
	w.in.Close()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.repeat != nil {
		w.repeat.Stop()
	}
}

func (w *fsevents) Signal() <-chan struct{} { return w.signal }

// MarkFilesystem has nothing to do. The stream covers every directory.
func (w *fsevents) MarkFilesystem(string) error { return nil }

func (w *fsevents) MarkDir(string, uint64) (string, error) { return "", nil }

func (w *fsevents) LimitReached() bool { return false }

func (w *fsevents) notify() {
	select {
	case w.signal <- struct{}{}:
	default:
	}
}

// read takes the records that the stream's callback writes to the pipe.
func (w *fsevents) read(r io.Reader) {
	buf := bufio.NewReaderSize(r, readSize)
	header := make([]byte, fseHeader)
	for {
		if _, err := io.ReadFull(buf, header); err != nil {
			return
		}
		path := make([]byte, binary.LittleEndian.Uint32(header[12:]))
		if _, err := io.ReadFull(buf, path); err != nil {
			return
		}
		w.mu.Lock()
		w.record(string(path), binary.LittleEndian.Uint32(header[8:]))
		w.mu.Unlock()
		w.notify()
	}
}

func (w *fsevents) record(path string, flags uint32) {
	if flags&(fseLost|fseWrapped) != 0 {
		w.lost = true
	}
	if rest, ok := strings.CutPrefix(path, dataVolume); ok && strings.HasPrefix(rest, "/") {
		path = rest
	}
	path = filepath.Clean(path)
	if c := w.cookies[filepath.Base(path)]; c != nil {
		delete(w.cookies, filepath.Base(path))
		close(c)
		return
	}
	entry := flags&fseEntry != 0 && flags&fseIsDir != 0
	w.add(path, entry)
	if flags&fseIsDir != 0 {
		return
	}
	w.recent[path] = true
	if w.repeat == nil {
		w.repeat = time.AfterFunc(repeatAfter, w.lookAgain)
	}
}

// lookAgain reports the files of the last interval a second time.
func (w *fsevents) lookAgain() {
	w.mu.Lock()
	for path := range w.recent {
		w.add(path, false)
	}
	clear(w.recent)
	w.repeat = nil
	w.mu.Unlock()
	w.notify()
}

func (w *fsevents) add(path string, entry bool) {
	dir := Dir{Path: filepath.Dir(path)}
	names := w.pending[dir]
	if names == nil {
		names = map[string]bool{}
		w.pending[dir] = names
	}
	names[filepath.Base(path)] = names[filepath.Base(path)] || entry
}

// Take waits until the stream reports a file that it makes itself. Events are
// ordered, so every earlier change has arrived by then.
func (w *fsevents) Take() Changes {
	late := !w.settle()
	w.mu.Lock()
	defer w.mu.Unlock()
	c := Changes{Dirs: w.pending, Lost: w.lost, Late: late}
	w.pending, w.lost = map[Dir]map[string]bool{}, false
	return c
}

func (w *fsevents) settle() bool {
	arrived := make(chan struct{})
	w.mu.Lock()
	w.next++
	name := fmt.Sprintf(".mcp-file-browser-%d-%d", os.Getpid(), w.next)
	w.cookies[name] = arrived
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.cookies, name)
		w.mu.Unlock()
	}()

	path := filepath.Join(w.temp, name)
	f, err := os.Create(path)
	if err != nil {
		return false
	}
	f.Close()
	defer os.Remove(path)
	select {
	case <-arrived:
		return true
	case <-time.After(cookieWait):
		return false
	}
}
