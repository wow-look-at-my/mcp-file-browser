package tree

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func file(name string, ino uint64, blocks int64) File {
	return File{Name: name, Ino: ino, Blocks: blocks, Size: blocks}
}

func linked(name string, ino uint64, blocks int64) File {
	f := file(name, ino, blocks)
	f.Multi = true
	return f
}

func dir(name string, dirs []*Dir, files ...File) *Dir {
	d := &Dir{Name: name, Dirs: dirs, Files: files}
	d.SortEntries()
	return d
}

func sample() *Tree {
	return New(dir("/r", []*Dir{
		dir("a", []*Dir{dir("node_modules", []*Dir{dir("node_modules", nil, file("x.js", 1, 10))}, file("y.js", 2, 20))}, linked("l1", 9, 100)),
		dir("b", nil, linked("l2", 9, 100), file("big.log", 3, 500), file(".bashrc", 4, 1)),
	}, file("top", 5, 7)))
}

func TestTotalsCountAnInodeOnce(t *testing.T) {
	r := sample()
	assert.Equal(t, Totals{Blocks: 638, Size: 638, Files: 6, Dirs: 4}, r.Root.Total)
	assert.Equal(t, int64(130), r.Root.Child("a").Total.Blocks)
	assert.Equal(t, int64(601), r.Root.Child("b").Total.Blocks)
}

func TestLinkedFileChangesEverywhere(t *testing.T) {
	r := sample()
	b := r.Root.Child("b")
	r.Apply(b, Update{Files: []File{linked("l2", 9, 300)}})
	assert.Equal(t, int64(330), r.Root.Child("a").Total.Blocks)
	assert.Equal(t, int64(801), b.Total.Blocks)
	assert.Equal(t, int64(838), r.Root.Total.Blocks)
	blocks, _ := r.Root.Child("a").File("l1").Usage()
	assert.Equal(t, int64(300), blocks)

	r.Apply(r.Root, Update{Gone: []string{"a"}})
	assert.Equal(t, int64(808), r.Root.Total.Blocks)
	r.Apply(b, Update{Gone: []string{"l2"}})
	assert.Equal(t, int64(508), r.Root.Total.Blocks)
	assert.Empty(t, r.links)
}

func TestApplySwapsFileAndDirectory(t *testing.T) {
	r := sample()
	gone := r.Apply(r.Root, Update{Files: []File{file("b", 8, 3)}, Dirs: []*Dir{dir("top", nil, file("in", 7, 4))}})
	require.Len(t, gone, 1)
	assert.Equal(t, "b", gone[0].Name)
	assert.Nil(t, r.Root.Child("b"))
	assert.Equal(t, "/r/top", r.Root.Child("top").Path())
	assert.Equal(t, int64(137), r.Root.Total.Blocks)
	assert.Equal(t, int64(4), r.Root.Total.Dirs)
}

func TestLookup(t *testing.T) {
	r := sample()
	d, _, _ := r.Lookup("/r/a/node_modules")
	require.NotNil(t, d)
	assert.Equal(t, "/r/a/node_modules", d.Path())
	d, above, missing := r.Lookup("/r/a/none/deeper")
	assert.Nil(t, d)
	assert.Equal(t, "a", above.Name)
	assert.Equal(t, "none", missing)
}

func names(rows []Row) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Path)
	}
	return out
}

func TestFind(t *testing.T) {
	root := sample().Root
	f, err := root.Find(Filter{Files: true, Limit: 2, Order: ByDisk})
	require.NoError(t, err)
	assert.Equal(t, []string{"/r/b/big.log", "/r/a/l1"}, names(f.Rows))
	assert.Equal(t, int64(6), f.Matches)
	assert.Equal(t, int64(638), f.Matched.Blocks)

	f, err = root.Find(Filter{Dirs: true, Pattern: "node_modules", Limit: 9, Order: ByDisk})
	require.NoError(t, err)
	assert.Equal(t, []string{"/r/a/node_modules", "/r/a/node_modules/node_modules"}, names(f.Rows))
	assert.Equal(t, int64(30), f.Matched.Blocks, "the inner directory is part of the outer one")

	f, err = root.Find(Filter{Files: true, MinDisk: 500, Limit: 9, Order: ByApparent})
	require.NoError(t, err)
	assert.Equal(t, []string{"/r/b/big.log"}, names(f.Rows))

	_, err = root.Find(Filter{Pattern: "["})
	assert.Error(t, err)
}

func TestExtensions(t *testing.T) {
	rows := sample().Root.Extensions(ByDisk)
	assert.Equal(t, []string{".log", NoExtension, ".js"}, names(rows))
	assert.Equal(t, int64(108), rows[1].Totals.Blocks, "a linked file counts once")
	assert.Equal(t, int64(4), rows[1].Totals.Files)
}

func TestChildrenOrder(t *testing.T) {
	root := sample().Root
	assert.Equal(t, []string{"/r/b", "/r/a", "/r/top"}, names(root.Children(ByDisk)))
	assert.Equal(t, []string{"/r/a", "/r/b", "/r/top"}, names(root.Children(ByFiles)))
}
