package watch

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/wow-look-at-my/mcp-file-browser/internal/asroot"
)

func socketpair(t *testing.T) (a, b *os.File) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	require.NoError(t, err)
	require.NoError(t, unix.SetNonblock(fds[0], true))
	return os.NewFile(uintptr(fds[0]), "a"), os.NewFile(uintptr(fds[1]), "b")
}

// TestTheHelperTellsOnlyWhatTheUserMaySee runs the helper for a user without
// rights. The drive is the same for everybody, the answer is not.
func TestTheHelperTellsOnlyWhatTheUserMaySee(t *testing.T) {
	if !asroot.Run(t) {
		return
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	for d := dir; d != "/"; d = filepath.Dir(d) {
		st, err := os.Stat(d)
		require.NoError(t, err)
		if st.Mode().Perm()&0o005 != 0o005 {
			require.NoError(t, os.Chmod(d, st.Mode().Perm()|0o055))
		}
	}
	const uid, team = 54321, 54322
	mode := map[string]os.FileMode{"open": 0o755, "secret": 0o700, "enter": 0o711, "team": 0o750, "other": 0o750}
	for name, m := range mode {
		require.NoError(t, os.MkdirAll(dir+"/"+name+"/sub", 0o755))
		require.NoError(t, os.Chmod(dir+"/"+name, m))
	}
	require.NoError(t, os.Chown(dir+"/team", 0, team))

	here, there := socketpair(t)
	ended := make(chan error, 1)
	go func() { ended <- serve(there, &reader{uid: uid, gid: uid, groups: []uint32{team}}) }()
	w := newRemote(here, func() {})
	require.NoError(t, w.hello())
	require.NoError(t, w.MarkFilesystem(dir))
	require.ErrorContains(t, w.MarkFilesystem(dir+"/secret"), "permission denied")
	require.ErrorContains(t, w.MarkFilesystem("tmp"), "not absolute")

	for name := range mode {
		require.NoError(t, os.WriteFile(dir+"/"+name+"/f", nil, 0o644))
		require.NoError(t, os.WriteFile(dir+"/"+name+"/sub/f", nil, 0o644))
	}
	select {
	case <-w.Signal():
	case <-time.After(5 * time.Second):
		require.Fail(t, "no signal")
	}
	c := w.Take()
	require.NoError(t, c.Err)
	for path, seen := range map[string]bool{
		"open": true, "open/sub": true, "team": true, "team/sub": true,
		"enter": false, "enter/sub": true, // A later mode lets a user pass, but not list.
		"secret": false, "secret/sub": false, "other": false, "other/sub": false,
	} {
		_, got := c.Dirs[dir+"/"+path]
		assert.Equal(t, seen, got, path)
	}

	w.Close()
	there.Close()
	require.NoError(t, <-ended, "the helper ends with the server")
	require.Error(t, w.Take().Err)
	require.Error(t, w.MarkFilesystem("/"))
}

func TestPeerIsWhoMadeTheSocket(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the helper is for Linux")
	}
	a, b := socketpair(t)
	defer a.Close()
	defer b.Close()
	r, err := peer(int(b.Fd()))
	require.NoError(t, err)
	assert.Equal(t, os.Getuid(), r.uid)
	groups, err := os.Getgroups()
	require.NoError(t, err)
	assert.Len(t, r.groups, len(groups))

	f, err := os.Open(os.DevNull)
	require.NoError(t, err)
	defer f.Close()
	_, err = peer(int(f.Fd()))
	require.ErrorContains(t, err, "socket of the server")
}

func TestAHelperThatFails(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the helper is for Linux")
	}
	_, err := startHelper([]string{"sh", "-c", "echo a password is required >&2; exit 1"})
	require.ErrorContains(t, err, "a password is required")
	require.ErrorContains(t, err, "mcp-file-browser install")
	_, err = startHelper([]string{"/none"})
	require.Error(t, err)
}

func TestRequests(t *testing.T) {
	var b bytes.Buffer
	require.NoError(t, writeRequest(&b, opMark, "/a b"))
	require.NoError(t, writeRequest(&b, opTake, ""))
	op, path, err := readRequest(&b)
	require.NoError(t, err)
	assert.Equal(t, "m/a b", string(op)+path)
	op, path, err = readRequest(&b)
	require.NoError(t, err)
	assert.Equal(t, "t", string(op)+path)

	_, _, err = readRequest(bytes.NewReader([]byte{opMark, 0xff, 0xff}))
	require.ErrorContains(t, err, "too long")
	_, _, err = readRequest(bytes.NewReader([]byte{opMark, 5, 0, 'x'}))
	require.Error(t, err)
}
