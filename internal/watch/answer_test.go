package watch

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

type scripted struct {
	signal  chan struct{}
	changes Changes
}

func (w *scripted) Signal() <-chan struct{}     { return w.signal }
func (w *scripted) Take() Changes               { return w.changes }
func (w *scripted) MarkFilesystem(string) error { return nil }
func (w *scripted) Close()                      {}

func TestBothSidesOfTheHelperSocket(t *testing.T) {
	// A name on Linux is bytes, not always text.
	want := Changes{Dirs: map[string]map[string]bool{"/a": {"f\xff": false, "d": true}}, Lost: true}
	source := &scripted{signal: make(chan struct{}, 1), changes: want}
	here, there := net.Pipe()
	ended := make(chan error, 1)
	var marked []string
	go func() {
		ended <- answer(there, source, func(path string) error {
			marked = append(marked, path)
			if path == "/no" {
				return errors.New("no")
			}
			return nil
		})
	}()
	w := newRemote(here, func() {})
	require.NoError(t, w.hello())
	require.NoError(t, w.MarkFilesystem("/yes"))
	require.EqualError(t, w.MarkFilesystem("/no"), "no")
	source.signal <- struct{}{}
	select {
	case <-w.Signal():
	case <-time.After(5 * time.Second):
		require.Fail(t, "no signal")
	}
	assert.Equal(t, want, w.Take())
	w.Close()
	require.NoError(t, <-ended)
	assert.Equal(t, []string{"/yes", "/no"}, marked)
	require.Error(t, w.Take().Err, "a closed watcher says so")
}

func TestAnswerStopsAtNonsense(t *testing.T) {
	here, there := net.Pipe()
	defer here.Close()
	ended := make(chan error, 1)
	go func() { ended <- answer(there, &scripted{}, nil) }()
	w := newRemote(here, func() {})
	require.NoError(t, w.hello())
	require.NoError(t, writeRequest(here, 'x', ""))
	require.ErrorContains(t, <-ended, "unknown request")
}

func TestAHelperFromAnotherVersion(t *testing.T) {
	here, there := net.Pipe()
	w := newRemote(here, func() {})
	require.NoError(t, there.Close())
	require.ErrorContains(t, w.hello(), "stopped")

	w = &remote{replies: make(chan reply, 1)}
	w.replies <- reply{Protocol: protocol + 1}
	require.ErrorContains(t, w.hello(), "another version")
}

func TestResolverChecksWhatItOpens(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the resolver is for Linux")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	fd, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	require.NoError(t, err)
	defer unix.Close(fd)
	var r *reader
	path, ok := r.path(fd)
	assert.True(t, ok)
	assert.Equal(t, dir, path)

	here, err := os.Open(dir)
	require.NoError(t, err)
	defer here.Close()
	fsid, err := fsidAt(int(here.Fd()))
	require.NoError(t, err)
	res := resolver{open: map[string]int{}}
	defer res.close()
	assert.GreaterOrEqual(t, res.at(place{path: dir, mount: fsid}), 0)
	assert.Equal(t, res.open[dir], res.at(place{path: dir, mount: fsid}), "one descriptor for each mount")
	assert.Negative(t, res.at(place{path: "/proc", mount: fsid}), "another filesystem is mounted there now")
	assert.Negative(t, res.at(place{path: dir + "/none", mount: fsid}))

	require.NoError(t, os.Remove(dir))
	_, ok = r.path(fd)
	assert.False(t, ok, "a deleted directory has no path")
}
