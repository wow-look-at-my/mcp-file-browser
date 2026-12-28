package watch

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fseRecord(path string, flags uint32) []byte {
	b := binary.LittleEndian.AppendUint64(nil, 1)
	b = binary.LittleEndian.AppendUint32(b, flags)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(path)))
	return append(b, path...)
}

func TestFSEventRecords(t *testing.T) {
	w := newFSEvents(t.TempDir())
	var in bytes.Buffer
	in.Write(fseRecord("/Users/a/file", 0x1000|0x10000))
	in.Write(fseRecord(dataVolume+"/Users/a/dir/", 0x100|fseIsDir))
	in.Write(fseRecord("/Users/a/dir", 0x400|fseIsDir))
	w.read(&in)
	want := map[Dir]map[string]bool{{Path: "/Users/a"}: {"file": false, "dir": true}}
	w.mu.Lock()
	assert.Equal(t, want, w.pending)
	assert.False(t, w.lost)
	w.pending = map[Dir]map[string]bool{}
	w.mu.Unlock()

	require.Eventually(t, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return len(w.pending) == 1
	}, 5*time.Second, 10*time.Millisecond, "a file is reported again")

	in.Write(fseRecord("/", 0x1|0x4))
	w.read(&in)
	assert.True(t, w.lost)
}

func TestTakeWaitsForItsOwnFile(t *testing.T) {
	w := newFSEvents(t.TempDir())
	assert.True(t, w.Take().Late, "nothing reports the file")

	go func() {
		for {
			names, _ := filepath.Glob(w.temp + "/.mcp-file-browser-*")
			for _, n := range names {
				w.read(bytes.NewReader(append(fseRecord("/x/before", 0x100), fseRecord(n, 0x100)...)))
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	c := w.Take()
	assert.False(t, c.Late)
	assert.Equal(t, map[Dir]map[string]bool{{Path: "/x"}: {"before": false}}, c.Dirs)
	left, err := os.ReadDir(w.temp)
	require.NoError(t, err)
	assert.Empty(t, left)
}

func TestFSEventsNeedsMacOS(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("the engine tests run the stream")
	}
	_, err := openFSEvents(t.TempDir())
	assert.Error(t, err)
}
