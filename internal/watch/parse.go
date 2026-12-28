// parse.go holds metadataLen.

package watch

import (
	"bytes"
	"encoding/binary"

	"golang.org/x/sys/unix"
)

// Sizes from linux/fanotify.h.
const (
	metadataLen = 24
	infoHeader  = 4
	// fidFixed covers the info header, the fsid, and the size and type of the handle.
	fidFixed = 20
)

// event is one directory entry that changed. key is the fsid and the file
// handle of the directory, byte for byte as the kernel reports them.
type event struct {
	key   string
	name  string
	entry bool // the entry itself came or went, and it is a directory
}

const entryMask = unix.FAN_CREATE | unix.FAN_DELETE | unix.FAN_MOVED_FROM | unix.FAN_MOVED_TO

// parse calls fn for each record in buf. It reports whether the kernel lost
// events. A record with impossible lengths ends the parse as a loss.
func parse(buf []byte, fn func(event)) (lost bool) {
	le := binary.LittleEndian
	for len(buf) >= metadataLen {
		size, meta := int(le.Uint32(buf)), int(le.Uint16(buf[6:]))
		if size < metadataLen || size > len(buf) || meta < metadataLen || meta > size {
			return true
		}
		mask := le.Uint64(buf[8:])
		info := buf[meta:size]
		buf = buf[size:]
		if mask&unix.FAN_Q_OVERFLOW != 0 {
			lost = true
			continue
		}
		for len(info) >= infoHeader {
			kind, n := info[0], int(le.Uint16(info[2:]))
			if n < infoHeader || n > len(info) {
				return true
			}
			record := info[:n]
			info = info[n:]
			if kind != unix.FAN_EVENT_INFO_TYPE_DFID_NAME || n < fidFixed {
				continue
			}
			end := fidFixed + int(le.Uint32(record[12:]))
			if end < fidFixed || end > n {
				return true
			}
			name, _, _ := bytes.Cut(record[end:], []byte{0})
			fn(event{
				key:   string(record[infoHeader:end]),
				name:  string(name),
				entry: mask&unix.FAN_ONDIR != 0 && mask&entryMask != 0,
			})
		}
	}
	return lost
}

// makeKey builds the key that the kernel will report for a directory.
func makeKey(fsid [2]int32, handle unix.FileHandle) string {
	le := binary.LittleEndian
	key := make([]byte, 0, fidFixed-infoHeader+handle.Size())
	key = le.AppendUint32(key, uint32(fsid[0]))
	key = le.AppendUint32(key, uint32(fsid[1]))
	key = le.AppendUint32(key, uint32(handle.Size()))
	key = le.AppendUint32(key, uint32(handle.Type()))
	return string(append(key, handle.Bytes()...))
}

// splitKey is the inverse of makeKey.
func splitKey(key string) (fsid [2]int32, handle unix.FileHandle) {
	le := binary.LittleEndian
	b := []byte(key)
	fsid = [2]int32{int32(le.Uint32(b)), int32(le.Uint32(b[4:]))}
	return fsid, unix.NewFileHandle(int32(le.Uint32(b[12:])), b[16:])
}
