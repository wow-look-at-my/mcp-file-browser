package server

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/wow-look-at-my/mcp-file-browser/internal/engine"
)

func TestStatusNamesEveryDrive(t *testing.T) {
	var b strings.Builder
	describe(&b, engine.Status{
		TTL:        time.Minute,
		Rescanning: true,
		Trees:      []engine.Indexed{{Root: "/", Joined: []string{"/mnt/a"}, ScannedAt: time.Now(), Unreadable: 2}},
		Running:    []*engine.IndexingError{{Path: "/mnt/b", Entries: 5, Elapsed: time.Second}},
		Unread:     []string{"/mnt/c"},
		Separate:   []string{"/dev/shm (tmpfs)"},
	})
	for _, want := range []string{
		"after 1m0s", "A new scan", "/mnt/b is not ready: 5 entries", "includes the drives at /mnt/a",
		"without read permission: 2", "no query needed them: /mnt/c", "/dev/shm (tmpfs)",
	} {
		assert.Contains(t, b.String(), want)
	}
}
