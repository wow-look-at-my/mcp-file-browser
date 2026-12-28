package engine

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/mcp-file-browser/internal/mounts"
)

// TestMountTableChanges needs no privileges: only the table changes, and the
// files under the mount point stay the same.
func TestMountTableChanges(t *testing.T) {
	opt := testOptions(t.TempDir())
	const root = "1 0 8:1 / / rw - ext4 /dev/a rw\n"
	var lines atomic.Value
	lines.Store(root)
	opt.readMounts = func() (mounts.Table, error) { return mounts.Parse(strings.NewReader(lines.Load().(string))) }
	write(t, opt.Root+"/top", 10)
	write(t, opt.Root+"/m/a", 10)
	write(t, opt.Root+"/m/b", 10)
	e := start(t, opt)
	m := e.opt.Root + "/m"
	assert.Equal(t, int64(3), total(t, e, "").Files)

	lines.Store(root + "2 1 0:9 / " + m + " rw - tmpfs tmpfs rw\n")
	assert.Equal(t, int64(1), total(t, e, "").Files, "a memory filesystem leaves the totals")
	assert.Equal(t, int64(2), total(t, e, m).Files, "and gets a tree of its own")
	require.NoError(t, e.Query(context.Background(), "", nil, func(v View) error {
		require.Len(t, v.Info.Skipped, 1)
		assert.Equal(t, m, v.Info.Skipped[0].Path)
		return nil
	}))
	require.NoError(t, os.Remove(m+"/a"))
	assert.Equal(t, int64(1), total(t, e, m).Files)

	lines.Store(root + "2 1 8:2 / " + m + " rw - ext4 /dev/b rw\n")
	assert.Equal(t, int64(2), total(t, e, "").Files, "a disk joins the totals")

	lines.Store(root)
	write(t, m+"/c", 10)
	assert.Equal(t, int64(3), total(t, e, "").Files)
}

func TestUnreadableMountTable(t *testing.T) {
	opt := testOptions(t.TempDir())
	opt.readMounts = func() (mounts.Table, error) { return mounts.Table{}, errors.New("no table") }
	require.ErrorContains(t, start(t, opt).Query(context.Background(), "", nil, nil), "no table")
}
