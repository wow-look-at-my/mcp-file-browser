package engine

import (
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/mcp-file-browser/internal/mounts"
	"github.com/wow-look-at-my/mcp-file-browser/internal/watch"
	"github.com/wow-look-at-my/mcp-file-browser/internal/watch/watchtest"
)

func TestMain(m *testing.M) { watchtest.Main(m) }

// fakeWatcher fails where a test tells it to.
type fakeWatcher struct {
	refuse string
	dead   error
}

func (w *fakeWatcher) Signal() <-chan struct{} { return nil }
func (w *fakeWatcher) Take() watch.Changes     { return watch.Changes{Err: w.dead} }
func (w *fakeWatcher) Close()                  {}
func (w *fakeWatcher) MarkFilesystem(path string) error {
	if path == w.refuse {
		return errors.New("no such luck")
	}
	return nil
}

func withFake(t *testing.T, e *Engine, w *fakeWatcher) *session {
	t.Helper()
	s, err := e.acquire()
	require.NoError(t, err)
	defer e.release()
	s.lock()
	defer s.unlock()
	s.watcher.Close()
	s.watcher = w
	return s
}

func TestNoIndexWithoutTheWatcher(t *testing.T) {
	opt := testOptions(t.TempDir())
	drives(t, &opt, "a", "b")
	e := start(t, opt)
	withFake(t, e, &fakeWatcher{refuse: e.opt.Root + "/b"})

	err := e.Query(t.Context(), e.opt.Root+"/b", nil, nil)
	require.ErrorContains(t, err, "cannot watch the filesystem")
	require.NoError(t, e.Query(t.Context(), "", nil, func(v View) error {
		assert.Equal(t, int64(1), v.Dir.Total.Files)
		require.Len(t, v.Missing, 1, "the answer names the drive that it leaves out")
		assert.Contains(t, v.Missing[0], e.opt.Root+"/b")
		return nil
	}))
}

func TestADeadWatcherEndsTheIndex(t *testing.T) {
	opt := testOptions(t.TempDir())
	write(t, opt.Root+"/f", 10)
	e := start(t, opt)
	dead := errors.New("the watcher died")
	withFake(t, e, &fakeWatcher{dead: dead})
	require.ErrorIs(t, e.Query(t.Context(), "", nil, nil), dead)
	assert.False(t, e.Live())
	assert.Equal(t, int64(1), total(t, e, "").Files, "the next question starts a new watcher")
}

func TestOnceNeedsNoWatcher(t *testing.T) {
	opt := testOptions(t.TempDir())
	opt.Once = true
	write(t, opt.Root+"/f", 10)
	e := start(t, opt)
	assert.Equal(t, int64(1), total(t, e, "").Files)
	assert.Nil(t, e.session.watcher)
}

// A new directory often gets the inode numbers of the one that was deleted.
func TestDeletedAndMadeAgain(t *testing.T) {
	opt := testOptions(t.TempDir())
	opt.readMounts = mounts.Read
	e := start(t, opt)
	for range 20 {
		write(t, opt.Root+"/d/x/old", 100)
		assert.Equal(t, int64(1), total(t, e, "").Files)
		require.NoError(t, os.RemoveAll(opt.Root+"/d"))
		require.NoError(t, os.MkdirAll(opt.Root+"/d/x", 0o755))
		assert.Equal(t, int64(0), total(t, e, "").Files)
	}
}
