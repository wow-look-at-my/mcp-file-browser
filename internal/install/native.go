// Package install gives the watch helper to root, and to nobody else.
package install

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
)

const elfHeaderLen = 64

var elfMagic = []byte("\x7fELF")

// machines are the e_machine values of ELF.
var machines = map[string]uint16{"amd64": 62, "arm64": 183}

// Native copies the program at src to dst as a plain ELF file.
//
// The program is an APE: one file for several systems, which starts as a shell
// script. As root, that script would write a loader into /tmp. The script holds
// the ELF header of each system as a printf line, for this conversion.
func Native(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	head := make([]byte, 16<<10)
	n, err := io.ReadFull(in, head)
	if err != nil && err != io.ErrUnexpectedEOF {
		return err
	}
	header, err := elfHeader(head[:n], machines[runtime.GOARCH])
	if err != nil {
		return fmt.Errorf("%s: %w", src, err)
	}
	if _, err := in.Seek(int64(len(header)), io.SeekStart); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.MultiReader(bytes.NewReader(header), in))
	// The umask of the caller must not decide who can run it.
	return errors.Join(err, out.Chmod(0o755), out.Sync(), out.Close())
}

func elfHeader(head []byte, machine uint16) ([]byte, error) {
	if bytes.HasPrefix(head, elfMagic) && len(head) >= elfHeaderLen {
		return head[:elfHeaderLen], nil
	}
	const start = `printf '\177ELF`
	for rest := head; ; {
		i := bytes.Index(rest, []byte(start))
		if i < 0 {
			return nil, errors.New("no ELF header for this machine")
		}
		rest = rest[i+len("printf '"):]
		text, _, ok := bytes.Cut(rest, []byte("'"))
		if !ok {
			return nil, errors.New("damaged ELF header")
		}
		h, err := unescape(text)
		if err != nil {
			return nil, err
		}
		if len(h) == elfHeaderLen && binary.LittleEndian.Uint16(h[18:]) == machine {
			return h, nil
		}
	}
}

// unescape reads the octal escapes of printf.
func unescape(text []byte) ([]byte, error) {
	var out []byte
	for i := 0; i < len(text); i++ {
		if text[i] != '\\' {
			out = append(out, text[i])
			continue
		}
		end := i + 1
		for end < len(text) && end < i+4 && text[end] >= '0' && text[end] <= '7' {
			end++
		}
		v, err := strconv.ParseUint(string(text[i+1:end]), 8, 8)
		if err != nil {
			return nil, fmt.Errorf("damaged ELF header: %w", err)
		}
		out = append(out, byte(v))
		i = end - 1
	}
	return out, nil
}
