package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/mcp-file-browser/internal/engine"
)

func connect(t *testing.T, root string) *mcp.ClientSession {
	t.Helper()
	e, err := engine.New(engine.Options{Root: root, TTL: time.Hour, Refresh: time.Hour})
	require.NoError(t, err)
	t.Cleanup(e.Close)
	there, here := mcp.NewInMemoryTransports()
	_, err = New(e, "test").Connect(context.Background(), there, nil)
	require.NoError(t, err)
	c, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(context.Background(), here, nil)
	require.NoError(t, err)
	t.Cleanup(func() { c.Close() })
	return c
}

func call(t *testing.T, c *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := c.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args, Meta: mcp.Meta{"progressToken": "p"}})
	require.NoError(t, err)
	require.Len(t, res.Content, 1)
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func fixture(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	for name, size := range map[string]int{"big/data.bin": 3 << 20, "big/deep/more.bin": 1 << 20, "small/a.txt": 5000, "top.log": 2 << 20} {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, make([]byte, size), 0o644))
	}
	return root
}

func TestTools(t *testing.T) {
	root := fixture(t)
	c := connect(t, root)
	for name, tc := range map[string]struct {
		tool string
		args map[string]any
		want []string
		not  []string
	}{
		"usage":    {"disk_usage", nil, []string{"4.0 MiB", "big/  (2 files)", "top.log", "4 files, 3 directories"}, []string{"more.bin", "WARNING"}},
		"depth":    {"disk_usage", map[string]any{"depth": 3}, []string{"  25.0%    deep/", "%      more.bin"}, nil},
		"limit":    {"disk_usage", map[string]any{"limit": 1}, []string{"... 2 more entries"}, []string{"top.log"}},
		"min size": {"disk_usage", map[string]any{"min_size": "1M"}, []string{"top.log", "... 1 more entries"}, []string{"small"}},
		"file":     {"disk_usage", map[string]any{"path": root + "/top.log"}, []string{"2.0 MiB on disk"}, nil},
		"apparent": {"disk_usage", map[string]any{"path": root + "/small", "sort": "apparent"}, []string{"4.9 KiB"}, nil},
		"find":     {"find_largest", map[string]any{"name": "*.bin"}, []string{"2 matches", "4.0 MiB on disk", "big/data.bin"}, []string{"top.log"}},
		"find dir": {"find_largest", map[string]any{"kind": "dir", "limit": 1}, []string{"3 matches", "/big/"}, []string{"small"}},
		"types":    {"usage_by_extension", map[string]any{"limit": 2}, []string{".bin  (2 files)", ".log", "... 1 more extensions"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			text, failed := call(t, c, tc.tool, tc.args)
			assert.False(t, failed, text)
			for _, w := range tc.want {
				assert.Contains(t, text, w)
			}
			for _, n := range tc.not {
				assert.NotContains(t, text, n)
			}
		})
	}
}

func TestBadArguments(t *testing.T) {
	c := connect(t, fixture(t))
	for tool, cases := range map[string][]map[string]any{
		"disk_usage":         {{"limit": -1}, {"sort": "name"}, {"min_size": "big"}, {"depth": 99}, {"path": "/none"}},
		"find_largest":       {{"limit": 5000}, {"sort": "x"}, {"min_size": "1X"}, {"kind": "link"}, {"name": "["}},
		"usage_by_extension": {{"limit": -1}, {"sort": "x"}},
	} {
		for _, args := range cases {
			_, failed := call(t, c, tool, args)
			assert.True(t, failed, "%s %v", tool, args)
		}
	}
}

func TestStatusDoesNotStartAScan(t *testing.T) {
	c := connect(t, fixture(t))
	text, _ := call(t, c, "status", nil)
	assert.Contains(t, text, "No index is in memory")

	call(t, c, "disk_usage", nil)
	text, _ = call(t, c, "status", map[string]any{"rescan": true})
	assert.Contains(t, text, "4 files, 3 directories")
	assert.Contains(t, text, "directories without a watcher: 0, without read permission: 0")
}

func TestSizes(t *testing.T) {
	for in, want := range map[string]int64{"": 0, "12": 12, "1k": 1024, "1.5G": 3 << 29, "2 MiB": 2 << 20, "3MB": 3 << 20} {
		got, err := parseSize(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	assert.Equal(t, "1023 B", humanSize(1023))
	assert.Equal(t, "1.5 KiB", humanSize(1536))
	assert.Equal(t, "2.0 TiB", humanSize(2<<40))
	assert.Equal(t, "2048.0 PiB", humanSize(2<<60))
}
