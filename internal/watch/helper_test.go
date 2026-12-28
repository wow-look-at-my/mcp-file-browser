package watch_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/wow-look-at-my/mcp-file-browser/internal/watch"
	"github.com/wow-look-at-my/mcp-file-browser/internal/watch/watchtest"
)

func TestMain(m *testing.M) { watchtest.Main(m) }

func needRoot(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("this test changes users or mounts, which needs root on Linux")
	}
}

func realTemp(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return dir
}

func run(t *testing.T, name string, args ...string) {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	require.NoError(t, err, "%s %v: %s", name, args, out)
}

// TestWholeDrive needs no scan. It proves that a watcher of / names a change
// by the path that a scan of / finds it at.
func TestWholeDrive(t *testing.T) {
	dir := realTemp(t)
	w, err := watch.Open("/")
	require.NoError(t, err)
	defer w.Close()
	require.NoError(t, w.MarkFilesystem(dir))
	require.NoError(t, os.WriteFile(dir+"/f", []byte("x"), 0o644))
	require.NoError(t, os.Mkdir(dir+"/d", 0o755))
	c := w.Take()
	require.NoError(t, c.Err)
	assert.False(t, c.Late)
	assert.False(t, c.Lost)
	assert.Equal(t, map[string]bool{"f": false, "d": true}, c.Dirs[dir])
}

func TestMarkNamesTheReason(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("FSEvents needs no marks")
	}
	w, err := watch.Open("/")
	require.NoError(t, err)
	defer w.Close()
	require.ErrorContains(t, w.MarkFilesystem("/none"), "no such file")
	require.Error(t, w.MarkFilesystem("/proc"), "a filesystem without file handles has no global watch")
}

func TestABindMountHasBothPaths(t *testing.T) {
	needRoot(t)
	dir := realTemp(t)
	require.NoError(t, os.MkdirAll(dir+"/a/sub", 0o755))
	require.NoError(t, os.MkdirAll(dir+"/b", 0o755))
	require.NoError(t, unix.Mount(dir+"/a", dir+"/b", "", unix.MS_BIND, ""))
	defer func() { _ = unix.Unmount(dir+"/b", unix.MNT_DETACH) }()
	w, err := watch.Open("/")
	require.NoError(t, err)
	defer w.Close()
	require.NoError(t, w.MarkFilesystem(dir))
	require.NoError(t, w.MarkFilesystem(dir+"/b"))
	require.NoError(t, os.WriteFile(dir+"/a/sub/f", nil, 0o644))
	require.NoError(t, os.WriteFile(dir+"/top", nil, 0o644))
	c := w.Take()
	assert.Contains(t, c.Dirs, dir+"/a/sub")
	assert.Contains(t, c.Dirs, dir+"/b/sub")
	assert.Contains(t, c.Dirs, dir)
	for path := range c.Dirs {
		_, err := os.Lstat(path)
		require.NoError(t, err, "every path must exist")
	}
}

// Ubuntu mounts a btrfs drive by its subvolumes. The kernel refuses a watch there.
func TestBtrfsSubvolumes(t *testing.T) {
	needRoot(t)
	if _, err := exec.LookPath("mkfs.btrfs"); err != nil {
		t.Skip("no btrfs-progs")
	}
	dir := realTemp(t)
	image := dir + "/image"
	f, err := os.Create(image)
	require.NoError(t, err)
	require.NoError(t, f.Truncate(256<<20))
	require.NoError(t, f.Close())
	run(t, "mkfs.btrfs", "-q", image)
	mount := func(options, at string) {
		require.NoError(t, os.MkdirAll(at, 0o755))
		run(t, "mount", "-o", "loop,"+options, image, at)
		t.Cleanup(func() { _ = unix.Unmount(at, unix.MNT_DETACH) })
	}
	mount("subvolid=5", dir+"/top")
	run(t, "btrfs", "subvolume", "create", dir+"/top/@")
	run(t, "btrfs", "subvolume", "create", dir+"/top/@home")
	run(t, "umount", dir+"/top")
	mount("subvol=@", dir+"/root")
	source := strings.Fields(mountLine(t, dir+"/root"))[0]
	require.NoError(t, os.MkdirAll(dir+"/root/home", 0o755))
	run(t, "mount", "-o", "subvol=@home", source, dir+"/root/home")
	t.Cleanup(func() { _ = unix.Unmount(dir+"/root/home", unix.MNT_DETACH) })

	w, err := watch.Open("/")
	require.NoError(t, err)
	defer w.Close()
	require.NoError(t, w.MarkFilesystem(dir+"/root"))
	require.NoError(t, w.MarkFilesystem(dir+"/root/home"))
	require.NoError(t, os.MkdirAll(dir+"/root/etc", 0o755))
	require.NoError(t, os.WriteFile(dir+"/root/etc/a", nil, 0o644))
	require.NoError(t, os.WriteFile(dir+"/root/home/b", nil, 0o644))
	run(t, "btrfs", "subvolume", "create", dir+"/root/nested")
	require.NoError(t, os.WriteFile(dir+"/root/nested/c", nil, 0o644))
	c := w.Take()
	assert.Contains(t, c.Dirs[dir+"/root/etc"], "a")
	assert.Contains(t, c.Dirs[dir+"/root/home"], "b")
	assert.Contains(t, c.Dirs[dir+"/root/nested"], "c")
	for path := range c.Dirs {
		_, err := os.Lstat(path)
		require.NoError(t, err, "every path must exist")
	}
}

func mountLine(t *testing.T, at string) string {
	t.Helper()
	b, err := os.ReadFile("/proc/self/mounts")
	require.NoError(t, err)
	for line := range strings.Lines(string(b)) {
		if strings.Contains(line, " "+at+" ") {
			return line
		}
	}
	require.Fail(t, "not mounted", at)
	return ""
}
