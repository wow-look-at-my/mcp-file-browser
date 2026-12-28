package server

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/mcp-file-browser/internal/watch/watchtest"
)

func TestMain(m *testing.M) { watchtest.Main(m) }

func TestTheNextCallSeesAChange(t *testing.T) {
	root := fixture(t)
	c := connect(t, root)
	find := func() string {
		text, failed := call(t, c, "find_largest", map[string]any{"name": "*.new"})
		assert.False(t, failed, text)
		return text
	}
	assert.Contains(t, find(), "0 matches")
	require.NoError(t, os.WriteFile(root+"/big/deep/a.new", make([]byte, 1<<20), 0o644))
	assert.Contains(t, find(), "1 matches")
	require.NoError(t, os.Remove(root+"/big/deep/a.new"))
	assert.Contains(t, find(), "0 matches")
}
