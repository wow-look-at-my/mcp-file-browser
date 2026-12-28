package engine

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/mcp-file-browser/internal/mounts"
)

// drives makes directories below the root that the mount table calls disks.
// No privilege is needed for that.
func drives(t *testing.T, opt *Options, paths ...string) {
	t.Helper()
	var table atomic.Value
	lines := "1 0 8:1 / / rw - ext4 /dev/a rw\n"
	for i, p := range paths {
		write(t, opt.Root+"/"+p+"/f", 1000)
		lines += fmt.Sprintf("%d 1 8:%d / %s/%s rw - ext4 /dev/%d rw\n", i+2, i+2, realPath(t, opt.Root), p, i)
	}
	table.Store(lines)
	opt.readMounts = func() (mounts.Table, error) { return mounts.Parse(strings.NewReader(table.Load().(string))) }
}

func realPath(t *testing.T, path string) string {
	t.Helper()
	e, err := New(testOptions(path))
	require.NoError(t, err)
	return e.opt.Root
}

func TestAQuestionReadsOnlyItsOwnDrive(t *testing.T) {
	eachMode(t, func(t *testing.T, opt Options) {
		drives(t, &opt, "mnt/a", "mnt/b", "mnt/b/inner")
		write(t, opt.Root+"/home/x", 10)
		e := start(t, opt)
		root := e.opt.Root

		assert.Equal(t, int64(1), total(t, e, root+"/mnt/a").Files)
		st, _ := e.Status()
		require.Len(t, st.Trees, 1)
		assert.Equal(t, root+"/mnt/a", st.Trees[0].Root)
		assert.Equal(t, []string{root, root + "/mnt/b", root + "/mnt/b/inner"}, st.Unread)

		assert.Equal(t, int64(1), total(t, e, root+"/home").Files)
		st, _ = e.Status()
		assert.Len(t, st.Trees, 2, "a directory of the root filesystem needs no other drive")

		assert.Equal(t, int64(2), total(t, e, root+"/mnt/b").Files, "a drive includes the drive mounted in it")
		assert.Equal(t, int64(3), total(t, e, root+"/mnt").Files)
		st, _ = e.Status()
		require.Len(t, st.Trees, 1, "the drives joined the tree around them")
		assert.Equal(t, []string{root + "/mnt/a", root + "/mnt/b", root + "/mnt/b/inner"}, st.Trees[0].Joined)
		assert.Empty(t, st.Unread)

		write(t, root+"/mnt/b/inner/new", 10)
		require.NoError(t, os.Remove(root+"/mnt/a/f"))
		assert.Equal(t, int64(4), total(t, e, "").Files, "events reach a joined drive")
		whole := opt
		whole.readMounts = mounts.Read
		assert.Equal(t, snapshot(t, start(t, whole)), snapshot(t, e), "joined drives add up like one scan")

		require.NoError(t, e.Rescan(t.Context(), nil))
		assert.Equal(t, int64(4), total(t, e, "").Files)
		st, _ = e.Status()
		assert.Len(t, st.Trees, 1)
	})
}

// TestChangesOnADriveThatIsBeingRead holds one scan open while queries of
// another drive take events off the watcher.
func TestChangesOnADriveThatIsBeingRead(t *testing.T) {
	eachMode(t, func(t *testing.T, opt Options) {
		drives(t, &opt, "a", "b")
		e := start(t, opt)
		root := e.opt.Root
		total(t, e, root+"/a")

		s := e.session
		s.lock()
		slow := newTask(root + "/b")
		s.scans[slow.root] = slow
		s.markMount(slow.root)
		skips := s.skipped(slow.root)
		s.unlock()
		r, err := s.scanRoot(slow.root, skips, &slow.entries)
		require.NoError(t, err)

		write(t, root+"/b/late", 10)
		write(t, root+"/a/other", 10)
		assert.Equal(t, int64(2), total(t, e, root+"/a").Files, "another drive answers meanwhile")
		s.lock()
		assert.NotEmpty(t, s.held)
		s.unlock()

		s.running.Add(1)
		s.finish(slow, r, nil)
		s.taskMu.Lock()
		s.tasks[slow.root] = slow
		s.taskMu.Unlock()
		close(slow.done)
		s.mu.RLock()
		assert.NotNil(t, r.tree.Root.File("late"))
		s.mu.RUnlock()
	})
}

func TestTooManyHeldChangesStartAScan(t *testing.T) {
	opt := testOptions(t.TempDir())
	e := start(t, opt)
	snapshot(t, e)
	s := e.session
	s.lock()
	s.scans["/x"] = newTask("/x")
	s.heldNames = maxHeld
	s.hold(watchDir{Path: "/x"}, map[string]bool{"f": false})
	assert.Empty(t, s.held)
	assert.True(t, s.stale.Load())
	delete(s.scans, "/x")
	s.unlock()
}

func TestProgressSaysHowMuchIsLeft(t *testing.T) {
	e := &IndexingError{Path: "/mnt/x", Entries: 25, Expected: 100, Elapsed: 10 * time.Second}
	assert.Equal(t, "/mnt/x is not ready: 25% done, 25 of about 100 entries in 10s, about 30s left", e.Error())
	e.Expected = 0
	assert.Equal(t, "/mnt/x is not ready: 25 entries read in 10s", e.Error())

	a, b := newTask("/a"), newTask("/b")
	a.expected, b.expected = 10, 20
	a.entries.Store(4)
	assert.Equal(t, int64(30), indexing("/", []*task{a, b}).Expected)
	b.expected = 0
	assert.Zero(t, indexing("/", []*task{a, b}).Expected, "one unknown drive makes the sum unknown")
}
