// scan.go holds blockUnit.

package engine

import "github.com/wow-look-at-my/mcp-file-browser/internal/tree"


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

