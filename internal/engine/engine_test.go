package engine

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/mcp-file-browser/internal/mounts"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
)

func testOptions(root string) Options {
	return Options{Root: root, TTL: time.Hour, Refresh: time.Hour, Workers: 4}
}

func start(t *testing.T, opt Options) *Engine {
	t.Helper()
	e, err := New(opt)
	require.NoError(t, err)
	t.Cleanup(e.Close)
	return e
}

// dump lists every directory with its totals, and every file with its usage.
func dump(d *tree.Dir) []string {
	var out []string
	d.Walk(func(d *tree.Dir) bool {
		out = append(out, fmt.Sprintf("%s %+v", d.Path(), d.Total))
		for i := range d.Files {
			blocks, size := d.Files[i].Usage()
			out = append(out, fmt.Sprintf("%s/%s %d %d", d.Path(), d.Files[i].Name, blocks, size))
		}
		return true
	})
	return out
}

func snapshot(t *testing.T, e *Engine) []string {
	t.Helper()
	var out []string
	require.NoError(t, e.Query(context.Background(), "", nil, func(v View) error {
		out = dump(v.Dir)
		return nil
	}))
	return out
}

func write(t *testing.T, path string, size int) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, make([]byte, size), 0o644))
}

func total(t *testing.T, e *Engine, path string) tree.Totals {
	t.Helper()
	var got tree.Totals
	require.NoError(t, e.Query(context.Background(), path, nil, func(v View) error {
		got = v.Dir.Total
		return nil
	}))
	return got
}

// eachMode runs a test with and without filesystem marks. Without privileges
// both runs use a mark on each directory.
func eachMode(t *testing.T, fn func(t *testing.T, opt Options)) {
	for _, per := range []bool{false, true} {
		t.Run(fmt.Sprintf("perDirectory=%v", per), func(t *testing.T) {
			opt := testOptions(t.TempDir())
			opt.PerDirectory = per
			fn(t, opt)
		})
	}
}

// requireWatcher stops a test that would only measure the lack of fanotify.
func requireWatcher(t *testing.T, e *Engine) {
	t.Helper()
	require.NoError(t, e.Query(context.Background(), "", nil, func(v View) error {
		require.NoError(t, v.Info.WatchError)
		require.False(t, v.Dir.Unwatched, "the test directory must be watchable")
		return nil
	}))
}

func TestChangesShowInTheNextQuery(t *testing.T) {
	eachMode(t, func(t *testing.T, opt Options) {
		root := opt.Root
		write(t, root+"/a/b/one", 100_000)
		write(t, root+"/a/two", 50_000)
		e := start(t, opt)
		requireWatcher(t, e)
		before := total(t, e, root)
		assert.Equal(t, int64(2), before.Files)
		assert.Equal(t, int64(2), before.Dirs)

		write(t, root+"/a/b/c/three", 200_000)
		after := total(t, e, root)
		assert.Equal(t, int64(3), after.Files)
		assert.Greater(t, after.Blocks, before.Blocks+199_000)

		f, err := os.OpenFile(root+"/a/two", os.O_APPEND|os.O_WRONLY, 0)
		require.NoError(t, err)
		_, err = f.Write(make([]byte, 1_000_000))
		require.NoError(t, err)
		if runtime.GOOS != "darwin" { // macOS reports a write when the file closes.
			assert.Equal(t, after.Size+1_000_000, total(t, e, root).Size, "a file that is still open for writing")
		}
		require.NoError(t, f.Close())
		assert.Equal(t, after.Size+1_000_000, total(t, e, root).Size)

		require.NoError(t, os.RemoveAll(root+"/a/b"))
		gone := total(t, e, root)
		assert.Equal(t, int64(1), gone.Files)
		assert.Equal(t, int64(1), gone.Dirs)
	})
}

func TestReplacedDirectoryIsReadAgain(t *testing.T) {
	eachMode(t, func(t *testing.T, opt Options) {
		root := opt.Root
		write(t, root+"/d/sub/old", 10_000)
		e := start(t, opt)
		requireWatcher(t, e)
		for i := range 20 {
			require.NoError(t, os.RemoveAll(root+"/d"))
			write(t, fmt.Sprintf("%s/d/sub/new%d", root, i), 20_000)
			assert.Equal(t, snapshot(t, start(t, opt)), snapshot(t, e))
		}
	})
}

func TestHardLinksCountOnce(t *testing.T) {
	eachMode(t, func(t *testing.T, opt Options) {
		root := opt.Root
		write(t, root+"/a/file", 1_000_000)
		require.NoError(t, os.Mkdir(root+"/b", 0o755))
		e := start(t, opt)
		requireWatcher(t, e)
		before := total(t, e, root)

		require.NoError(t, os.Link(root+"/a/file", root+"/b/file"))
		linked := total(t, e, root)
		assert.InDelta(t, before.Size, linked.Size, 100_000, "the second name adds no bytes to the common parent")
		assert.Equal(t, before.Files+1, linked.Files)
		assert.Greater(t, total(t, e, root+"/b").Size, int64(1_000_000), "each directory shows the file by itself")

		require.NoError(t, os.Remove(root+"/a/file"))
		assert.Less(t, total(t, e, root+"/a").Size, int64(1_000_000))
		assert.Greater(t, total(t, e, root).Size, int64(1_000_000), "one name still holds the bytes")
	})
}

// TestRandomChanges compares the live index with a new scan of the same disk.
func TestRandomChanges(t *testing.T) {
	eachMode(t, func(t *testing.T, opt Options) {
		root := opt.Root
		rng := rand.New(rand.NewPCG(1, 2))
		dirs := []string{root}
		for i := range 40 {
			d := filepath.Join(dirs[rng.IntN(len(dirs))], fmt.Sprintf("d%d", i))
			require.NoError(t, os.Mkdir(d, 0o755))
			dirs = append(dirs, d)
		}
		e := start(t, opt)
		requireWatcher(t, e)
		pick := func() string { return dirs[rng.IntN(len(dirs))] }
		name := func(kind string) string { return filepath.Join(pick(), fmt.Sprintf("%s%d", kind, rng.IntN(12))) }

		// Many of these fail because an earlier change took the path away.
		// Only the state of the disk afterwards matters.
		for round := range 40 {
			for range 60 {
				switch rng.IntN(8) {
				case 0, 1, 2:
					_ = os.WriteFile(name("f"), make([]byte, rng.IntN(40_000)), 0o644)
				case 3:
					_ = os.Remove(name("f"))
				case 4:
					_ = os.Link(name("f"), name("f"))
				case 5:
					_ = os.Rename(name("f"), name("f"))
				case 6:
					_ = os.Rename(pick(), name("m"))
				case 7:
					_ = os.MkdirAll(pick(), 0o755)
				}
			}
			if round%7 == 6 {
				_ = os.RemoveAll(dirs[1+rng.IntN(len(dirs)-1)])
			}
			live := snapshot(t, e)
			require.Equal(t, snapshot(t, start(t, opt)), live, "round %d", round)
			out, err := exec.Command("du", "-sk", root).Output()
			require.NoError(t, err)
			require.Equal(t, fmt.Sprintf("%d\t%s\n", total(t, e, "").Blocks/1024, root), string(out), "round %d", round)
		}
	})
}

func TestChangesDuringTheScan(t *testing.T) {
	eachMode(t, func(t *testing.T, opt Options) {
		root := opt.Root
		for i := range 300 {
			write(t, fmt.Sprintf("%s/d%d/f", root, i), 10)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for i := range 300 {
				_ = os.WriteFile(fmt.Sprintf("%s/d%d/f", root, i), make([]byte, 9000), 0o644)
				_ = os.MkdirAll(fmt.Sprintf("%s/d%d/x/y", root, i), 0o755)
			}
		}()
		e := start(t, opt)
		snapshot(t, e)
		<-done
		assert.Equal(t, snapshot(t, start(t, opt)), snapshot(t, e))
	})
}

func TestIndexExpiresAfterTheLastQuery(t *testing.T) {
	opt := testOptions(t.TempDir())
	opt.TTL = 300 * time.Millisecond
	e := start(t, opt)
	assert.False(t, e.Live())
	snapshot(t, e)
	assert.True(t, e.Live())
	for range 4 {
		time.Sleep(150 * time.Millisecond)
		snapshot(t, e)
		assert.True(t, e.Live(), "a query starts the TTL again")
	}
	require.Eventually(t, func() bool { return !e.Live() }, 5*time.Second, 20*time.Millisecond)
	write(t, opt.Root+"/later", 10)
	assert.Equal(t, int64(1), total(t, e, "").Files)
}

func TestWithoutAWatcherOnlyScansFindChanges(t *testing.T) {
	opt := testOptions(t.TempDir())
	write(t, opt.Root+"/a/one", 10)
	e := start(t, opt)
	snapshot(t, e)
	s := e.session
	s.lock()
	s.watcher.Close()
	s.watcher = nil
	for _, r := range s.trees {
		r.tree.Root.Walk(func(d *tree.Dir) bool { d.Unwatched = true; return true })
	}
	s.unlock()
	require.True(t, s.unwatched())

	write(t, opt.Root+"/a/two", 10)
	assert.Equal(t, int64(2), total(t, e, opt.Root+"/a").Files, "a query lists the directory that it names")
	write(t, opt.Root+"/a/b/c/three", 10)
	require.NoError(t, e.Rescan(context.Background(), nil))
	assert.Equal(t, int64(3), total(t, e, "").Files)
}

func TestLostEventsStartAScan(t *testing.T) {
	opt := testOptions(t.TempDir())
	e := start(t, opt)
	snapshot(t, e)
	s := e.session
	s.lock()
	s.watcher.Take()
	write(t, opt.Root+"/a", 10)
	s.watcher.Take()
	s.stale.Store(true)
	s.unlock()
	s.requestRescan()
	require.Eventually(t, func() bool { return total(t, e, "").Files == 1 && !s.stale.Load() }, 5*time.Second, 10*time.Millisecond)
}

func TestMaxWaitAnswersBeforeTheScanEnds(t *testing.T) {
	opt := testOptions(t.TempDir())
	opt.MaxWait = 30 * time.Millisecond
	write(t, opt.Root+"/a", 10)
	e := start(t, opt)
	s, err := e.acquire()
	require.NoError(t, err)
	s.lock() // The scan needs the token, so it cannot end.
	var indexing *IndexingError
	require.ErrorAs(t, e.Query(context.Background(), "", nil, nil), &indexing)
	assert.Contains(t, indexing.Error(), "not ready")
	s.unlock()
	e.release()
	require.Eventually(t, func() bool {
		return e.Query(context.Background(), "", nil, func(View) error { return nil }) == nil
	}, 5*time.Second, 10*time.Millisecond)
}

func TestExcludesHoldForNewEntries(t *testing.T) {
	eachMode(t, func(t *testing.T, opt Options) {
		opt.Excludes = []string{"skip", "*.tmp"}
		write(t, opt.Root+"/skip/a", 10)
		write(t, opt.Root+"/keep/a", 10)
		e := start(t, opt)
		assert.Equal(t, int64(1), total(t, e, "").Files)
		write(t, opt.Root+"/skip/b", 10)
		write(t, opt.Root+"/keep/skip/b", 10)
		write(t, opt.Root+"/keep/x.tmp", 10)
		assert.Equal(t, int64(1), total(t, e, "").Files)
		err := e.Query(context.Background(), opt.Root+"/skip", nil, nil)
		require.ErrorContains(t, err, "excluded")
	})
}

func TestQueryErrors(t *testing.T) {
	opt := testOptions(t.TempDir())
	write(t, opt.Root+"/file", 10)
	require.NoError(t, os.Symlink(opt.Root+"/file", opt.Root+"/link"))
	e := start(t, opt)
	require.ErrorIs(t, e.Query(context.Background(), opt.Root+"/none", nil, nil), os.ErrNotExist)
	require.ErrorContains(t, e.Query(context.Background(), "/", nil, nil), "outside")
	require.NoError(t, e.Query(context.Background(), opt.Root+"/link", nil, func(v View) error {
		assert.Equal(t, "file", v.File.Name)
		return nil
	}))
}

func TestNewRejectsBadOptions(t *testing.T) {
	for name, change := range map[string]func(*Options){
		"ttl":     func(o *Options) { o.TTL = 0 },
		"refresh": func(o *Options) { o.Refresh = -1 },
		"exclude": func(o *Options) { o.Excludes = []string{"["} },
		"root":    func(o *Options) { o.Root += "/none" },
	} {
		opt := testOptions(t.TempDir())
		change(&opt)
		_, err := New(opt)
		assert.Error(t, err, name)
	}
}

func TestVirtualFilesystemsAreRefused(t *testing.T) {
	e := start(t, testOptions("/"))
	s, err := e.acquire()
	require.NoError(t, err)
	defer e.release()
	_, err = s.rootFor("/dev/none")
	require.ErrorContains(t, err, "stores no files")
	assert.True(t, strings.HasPrefix(err.Error(), "/dev"))

	s.mu.Lock()
	s.table.Mounts = []mounts.Mount{{Path: "/", Type: "ext4"}, {Path: "/dev", Type: "devtmpfs"}, {Path: "/dev/shm", Type: "tmpfs"}}
	s.mu.Unlock()
	root, err := s.rootFor("/dev/shm/x")
	require.NoError(t, err, "a usable mount inside an unusable one")
	assert.Equal(t, "/dev/shm", root)
}

func BenchmarkQueryAfterChange(b *testing.B) {
	root := b.TempDir()
	for i := range 200 {
		for j := range 20 {
			d := fmt.Sprintf("%s/d%d/e%d", root, i, j)
			require.NoError(b, os.MkdirAll(d, 0o755))

			require.NoError(b, os.WriteFile(d+"/f", []byte("x"), 0o644))

		}
	}
	e, err := New(testOptions(root))
	require.NoError(b, err)

	defer e.Close()
	for b.Loop() {
		require.NoError(b, os.WriteFile(root+"/d0/e0/f", []byte("y"), 0o644))

		require.NoError(b, e.Query(context.Background(), "", nil, func(View) error { return nil }))

	}
}
