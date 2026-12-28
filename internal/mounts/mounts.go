// Package mounts decides which mounted filesystems belong to a disk index.
package mounts

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/wow-look-at-my/go-containers/set"
	fstree "github.com/wow-look-at-my/go-fs-tree-fast"
)

// Mount is one line of the mount table.
type Mount struct {
	Path   string
	Type   string
	Source string
	dev    string // major:minor
	root   string // the part of the filesystem that is mounted
}

// Table is one reading of the mount table.
type Table struct {
	Mounts []Mount
}

// unusable filesystems hold no files that anybody stored.
var unusable = set.Of[string]("proc", "sysfs", "devtmpfs", "devpts", "cgroup", "cgroup2", "pstore", "securityfs", "debugfs", "tracefs",
	"fusectl", "configfs", "autofs", "mqueue", "hugetlbfs", "binfmt_misc", "rpc_pipefs", "bpf", "efivarfs", "nsfs")

// offDisk filesystems use no space of their own on a local drive. A squashfs
// is an image file that the index counts already. An overlay repeats its layers.
var offDisk = set.Of[string]("tmpfs", "ramfs", "squashfs", "erofs", "iso9660", "overlay",
	"nfs", "nfs4", "cifs", "smb3", "smbfs", "9p", "afs", "glusterfs", "ceph", "davfs", "virtiofs")

// Usable reports whether the mount can be indexed at all.
func (m Mount) Usable() bool { return !unusable.Contains(m.Type) }

func (m Mount) onDisk() bool {
	fuse := m.Type == "fuse" || strings.HasPrefix(m.Type, "fuse.")
	return m.Usable() && !fuse && !offDisk.Contains(m.Type)
}

// darwin has no mount table under /proc. /System/Volumes repeats the paths
// under / through firmlinks. /Volumes holds other drives and network shares.
var darwin = Table{Mounts: []Mount{
	{Path: "/", Type: "apfs", dev: "/", root: "/"},
	{Path: "/dev", Type: "devtmpfs", dev: "/dev", root: "/"},
	{Path: "/System/Volumes", Type: "overlay", dev: "/System/Volumes", root: "/"},
	{Path: "/Volumes", Type: "overlay", dev: "/Volumes", root: "/"},
}}

// Read returns the current mount table.
func Read() (Table, error) {
	if runtime.GOOS == "darwin" {
		return darwin, nil
	}
	f, err := os.Open("/proc/self/mountinfo")
	if errors.Is(err, fs.ErrNotExist) && runtime.GOOS != "linux" {
		return Table{}, nil
	}
	if err != nil {
		return Table{}, err
	}
	defer f.Close()
	return Parse(f)
}

var unescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

// Parse reads the format of /proc/self/mountinfo.
func Parse(r io.Reader) (Table, error) {
	var t Table
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		head, tail, ok := strings.Cut(sc.Text(), " - ")
		left, right := strings.Fields(head), strings.Fields(tail)
		if !ok || len(left) < 5 || len(right) < 2 {
			continue
		}
		m := Mount{Path: unescape.Replace(left[4]), Type: right[0], Source: unescape.Replace(right[1]), dev: left[2], root: unescape.Replace(left[3])}
		// A later mount on the same path hides the earlier one.
		t.Mounts = slices.DeleteFunc(t.Mounts, func(old Mount) bool { return old.Path == m.Path })
		t.Mounts = append(t.Mounts, m)
	}
	return t, sc.Err()
}

// At returns the mount that holds path.
func (t Table) At(path string) (Mount, bool) {
	var best Mount
	for _, m := range t.Mounts {
		if fstree.IsWithin(path, m.Path) && len(m.Path) > len(best.Path) {
			best = m
		}
	}
	return best, best.Path != ""
}

// Split sorts the mounts below root into those that a walk of root enters and
// those that it skips. The mount that holds root itself is always entered.
func (t Table) Split(root string) (enter, skip []Mount) {
	home, ok := t.At(root)
	if ok {
		enter = append(enter, home)
	}
	below := slices.DeleteFunc(slices.Clone(t.Mounts), func(m Mount) bool {
		return m.Path == home.Path || !fstree.IsWithin(m.Path, root)
	})
	slices.SortStableFunc(below, func(a, b Mount) int { return len(a.Path) - len(b.Path) })
	for _, m := range below {
		if m.onDisk() && !repeats(m, enter) {
			enter = append(enter, m)
			continue
		}
		skip = append(skip, m)
	}
	return enter, skip
}

// repeats reports whether an entered mount already shows the files of m, as
// with a bind mount.
func repeats(m Mount, entered []Mount) bool {
	return slices.ContainsFunc(entered, func(e Mount) bool {
		return e.dev == m.dev && fstree.IsWithin(filepath.Clean(m.root), filepath.Clean(e.root))
	})
}
