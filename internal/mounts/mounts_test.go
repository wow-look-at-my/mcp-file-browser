package mounts

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const table = `22 28 0:21 / /proc rw - proc proc rw
28 1 254:0 /@ / rw - btrfs /dev/vda rw
29 28 254:0 /@home /home rw - btrfs /dev/vda rw
30 28 254:0 /@/srv /mnt/bind rw - btrfs /dev/vda rw
31 28 254:16 / /mnt/usb\040disk rw shared:1 - ext4 /dev/vdb rw
32 28 0:40 / /tmp rw - tmpfs tmpfs rw
33 28 0:41 / /mnt/nas rw - nfs4 nas:/x rw
34 28 0:42 / /mnt/remote rw - fuse.sshfs host: rw
35 28 7:1 / /snap/core/1 ro - squashfs /dev/loop1 ro
bad line
`

func paths(ms []Mount) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Path)
	}
	return out
}

func TestSplit(t *testing.T) {
	m, err := Parse(strings.NewReader(table))
	require.NoError(t, err)
	enter, skip := m.Split("/")
	assert.Equal(t, []string{"/", "/home", "/mnt/usb disk"}, paths(enter))
	assert.ElementsMatch(t, []string{"/proc", "/mnt/bind", "/tmp", "/mnt/nas", "/mnt/remote", "/snap/core/1"}, paths(skip))

	enter, skip = m.Split("/tmp")
	assert.Equal(t, []string{"/tmp"}, paths(enter), "a root is indexed whatever its type")
	assert.Empty(t, skip)
}

func TestAt(t *testing.T) {
	m, err := Parse(strings.NewReader(table))
	require.NoError(t, err)
	at, ok := m.At("/mnt/usb disk/x")
	require.True(t, ok)
	assert.Equal(t, "/dev/vdb", at.Source)
	at, _ = m.At("/proc/self")
	assert.False(t, at.Usable())
}

func TestReadFindsTheRoot(t *testing.T) {
	m, err := Read()
	require.NoError(t, err)
	at, ok := m.At("/")
	require.True(t, ok)
	assert.Equal(t, "/", at.Path)
}
