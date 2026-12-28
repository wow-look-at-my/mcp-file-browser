package engine

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func mountTmpfs(t *testing.T, path string) {
	t.Helper()
	err := unix.Mount("tmpfs", path, "tmpfs", 0, "size=1m")
	if err != nil {
		t.Skipf("mount needs root: %v", err)
	}
	t.Cleanup(func() { _ = unix.Unmount(path, unix.MNT_DETACH) }) // The test may unmount it first.
}

func TestMountsMoveInAndOut(t *testing.T) {
	eachMode(t, func(t *testing.T, opt Options) {
		root := opt.Root
		write(t, root+"/m/under", 10)
		write(t, root+"/top", 10)
		e := start(t, opt)
		assert.Equal(t, int64(2), total(t, e, "").Files)

		mountTmpfs(t, root+"/m")
		write(t, root+"/m/a", 10)
		write(t, root+"/m/b", 10)
		write(t, root+"/m/c", 10)
		assert.Equal(t, int64(3), total(t, e, root+"/m").Files, "a query for the mount indexes it")
		assert.Equal(t, int64(1), total(t, e, "").Files, "memory is no part of the drive")
		require.NoError(t, os.Remove(root+"/m/a"))
		assert.Equal(t, int64(2), total(t, e, root+"/m").Files)

		require.NoError(t, unix.Unmount(root+"/m", 0), "the index must not keep a filesystem busy")
		assert.Equal(t, int64(2), total(t, e, "").Files)
		assert.Equal(t, int64(1), total(t, e, root+"/m").Files)
	})
}

func TestUnreadableDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	opt := testOptions(t.TempDir())
	write(t, opt.Root+"/closed/file", 10)
	require.NoError(t, os.Chmod(opt.Root+"/closed", 0))
	t.Cleanup(func() { _ = os.Chmod(opt.Root+"/closed", 0o755) })
	e := start(t, opt)
	require.NoError(t, e.Query(context.Background(), "", nil, func(v View) error {
		assert.True(t, v.Dir.Child("closed").Unreadable)




		return nil
	}))
	st, _ := e.Status()
	assert.Equal(t, int64(1), st.Trees[0].Unreadable)
	assert.Zero(t, st.Trees[0].Unwatched, "a new scan cannot help, so it must not start")
}
