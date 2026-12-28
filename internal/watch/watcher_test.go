package watch

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWholeDrive needs no scan. It proves that a watcher of / names a change
// by the path that a scan of / finds it at.
func TestWholeDrive(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	w, err := Open("/")
	require.NoError(t, err)
	defer w.Close()
	if err := w.MarkFilesystem(dir); err != nil {
		t.Skipf("a filesystem mark needs root: %v", err)
	}
	require.NoError(t, os.WriteFile(dir+"/f", []byte("x"), 0o644))
	require.NoError(t, os.Mkdir(dir+"/d", 0o755))
	c := w.Take()
	assert.False(t, c.Late)
	assert.False(t, c.Lost)
	assert.Equal(t, map[string]bool{"f": false, "d": true}, c.Dirs[Dir{Path: dir}])
}
