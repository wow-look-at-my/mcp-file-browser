// scan.go holds blockUnit.

package engine

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"time"

	"golang.org/x/sys/unix"

	fstree "github.com/wow-look-at-my/go-fs-tree-fast"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
)

// blockUnit is the unit of st_blocks, whatever the filesystem block size is.
const blockUnit = 512

// unmark forgets the marks of a detached subtree. The kernel drops its own
// side when the directory is deleted.
func (s *session) unmark(root *tree.Dir) {
	root.Walk(func(d *tree.Dir) bool {
		if d.Mark != "" && s.marks[d.Mark] == d {
			delete(s.marks, d.Mark)
		}
		return true
	})
}

func dirFromStat(name string, st *unix.Stat_t) *tree.Dir {
	return &tree.Dir{Name: name, Blocks: int64(st.Blocks) * blockUnit, Size: st.Size, Dev: uint64(st.Dev), Ino: st.Ino}
}

