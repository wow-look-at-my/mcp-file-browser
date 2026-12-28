package watch

import (
	"encoding/binary"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func record(mask uint64, key, name string) []byte {
	le := binary.LittleEndian
	info := []byte{unix.FAN_EVENT_INFO_TYPE_DFID_NAME, 0, 0, 0}
	info = append(append(append(info, key...), name...), 0)
	le.PutUint16(info[2:], uint16(len(info)))
	b := make([]byte, metadataLen)
	le.PutUint32(b, uint32(metadataLen+len(info)))
	le.PutUint16(b[6:], metadataLen)
	le.PutUint64(b[8:], mask)
	return append(b, info...)
}

func collect(buf []byte) (events []event, lost bool) {
	lost = parse(buf, func(e event) { events = append(events, e) })
	return events, lost
}

func TestParse(t *testing.T) {
	key := makeKey([2]int32{-5, 7}, unix.NewFileHandle(1, []byte("handle!!")))
	buf := append(record(unix.FAN_MODIFY, key, "file"), record(unix.FAN_CREATE|unix.FAN_ONDIR, key, "sub")...)
	events, lost := collect(buf)
	assert.False(t, lost)
	assert.Equal(t, []event{{key, "file", false}, {key, "sub", true}}, events)

	fsid, handle := splitKey(key)
	assert.Equal(t, key, makeKey(fsid, handle))

	_, lost = collect(record(unix.FAN_Q_OVERFLOW, key, "x"))
	assert.True(t, lost)
}

func TestParseReportsDamageAsLoss(t *testing.T) {
	key := makeKey([2]int32{1, 2}, unix.NewFileHandle(1, []byte("handle!!")))
	good := record(unix.FAN_MODIFY, key, "file")
	for name, damage := range map[string]func([]byte){
		"event size":  func(b []byte) { b[0] = 200 },
		"info size":   func(b []byte) { b[metadataLen+2] = 200 },
		"handle size": func(b []byte) { b[metadataLen+12] = 200 },
	} {
		b := append([]byte(nil), good...)
		damage(b)
		_, lost := collect(b)
		assert.True(t, lost, name)
	}
}

func TestDirectoryMark(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only fanotify has marks")
	}
	dir := t.TempDir()
	w, err := Open(dir)
	require.NoError(t, err)
	defer w.Close()
	var st unix.Stat_t
	require.NoError(t, unix.Lstat(dir, &st))
	mark, err := w.MarkDir(dir, uint64(st.Dev))
	require.NoError(t, err)
	require.NotEmpty(t, mark)
	require.NoError(t, os.WriteFile(dir+"/f", []byte("x"), 0o644))
	require.NoError(t, os.Mkdir(dir+"/d", 0o755))

	select {
	case <-w.Signal():
	case <-time.After(5 * time.Second):
		require.Fail(t, "no signal")
	}
	c := w.Take()
	assert.False(t, c.Lost)
	assert.Equal(t, map[string]map[string]bool{{Mark: mark}: {"f": false, "d": true}}, c.Dirs)
	assert.Empty(t, w.Take().Dirs)
	assert.False(t, w.LimitReached())

	_, err = w.MarkDir(dir+"/none", uint64(st.Dev))
	require.ErrorIs(t, err, unix.ENOENT)
}

func TestTooManyPendingEntriesIsALoss(t *testing.T) {
	w := &fanotify{pending: map[string]map[string]bool{}, count: maxPending}
	w.record(event{key: "k", name: "n"})
	assert.True(t, w.lost)
	assert.Empty(t, w.pending)
}
