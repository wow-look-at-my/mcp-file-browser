package watch

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// piped is a fanotify watcher that reads from a pipe in place of the kernel.
func piped(t *testing.T) (*fanotify, *os.File) {
	t.Helper()
	var fds [2]int
	require.NoError(t, unix.Pipe(fds[:]))
	require.NoError(t, unix.SetNonblock(fds[0], true))
	stop, stopW, err := os.Pipe()
	require.NoError(t, err)
	w := &fanotify{
		fd: fds[0], stop: stop, stopW: stopW, done: make(chan struct{}), signal: make(chan struct{}, 1),
		buf: make([]byte, readSize), pending: map[string]map[string]bool{},
	}
	go w.loop()
	return w, os.NewFile(uintptr(fds[1]), "kernel")
}

func waitForSignal(t *testing.T, w Watcher) {
	t.Helper()
	select {
	case <-w.Signal():
	case <-time.After(5 * time.Second):
		require.Fail(t, "no signal")
	}
}

func TestTheQueueIsReadInTheBackground(t *testing.T) {
	w, kernel := piped(t)
	defer kernel.Close()
	key := makeKey([2]int32{1, 2}, unix.NewFileHandle(1, []byte("handle!!")))
	_, err := kernel.Write(append(record(unix.FAN_MODIFY, key, "f"), record(unix.FAN_CREATE|unix.FAN_ONDIR, key, "f")...))
	require.NoError(t, err)
	waitForSignal(t, w)
	w.mu.Lock()
	assert.Equal(t, map[string]map[string]bool{key: {"f": true}}, w.pending)
	w.mu.Unlock()

	w.places = []place{{path: "/", events: [2]int32{3, 4}}}
	c := w.Take()
	assert.Empty(t, c.Dirs, "no watched mount has this filesystem")
	assert.False(t, c.Lost)

	_, err = kernel.Write(record(unix.FAN_Q_OVERFLOW, key, ""))
	require.NoError(t, err)
	waitForSignal(t, w)
	assert.True(t, w.Take().Lost)
	assert.False(t, w.Take().Lost, "a loss is reported one time")
	w.Close()
	assert.Empty(t, w.Take().Dirs)
}
