package install

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/mcp-file-browser/internal/asroot"
)

func TestNativeFindsTheHeaderOfThisMachine(t *testing.T) {
	header := func(machine uint16) (raw []byte, line string) {
		raw = make([]byte, elfHeaderLen)
		copy(raw, elfMagic)
		binary.LittleEndian.PutUint16(raw[18:], machine)
		line = `printf '\177ELF`
		for _, b := range raw[4:] {
			line += "\\" + string([]byte{'0' + b>>6, '0' + b>>3&7, '0' + b&7})
		}
		return raw, line + "' >&7\n"
	}
	_, other := header(1)
	want, mine := header(machines[runtime.GOARCH])
	program := "MZqFpD='\n" + other + mine + string(make([]byte, 9000)) + "body"
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(dir+"/ape", []byte(program), 0o644))
	require.NoError(t, Native(dir+"/ape", dir+"/elf"))
	got, err := os.ReadFile(dir + "/elf")
	require.NoError(t, err)
	assert.Equal(t, string(want)+program[elfHeaderLen:], string(got))
	st, err := os.Stat(dir + "/elf")
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), st.Mode().Perm())

	require.NoError(t, Native(dir+"/elf", dir+"/again"), "an ELF file stays as it is")
	again, err := os.ReadFile(dir + "/again")
	require.NoError(t, err)
	assert.Equal(t, got, again)

	require.Error(t, Native(dir+"/ape", dir+"/elf"), "it must not write through an existing file")
	for name, bad := range map[string]string{"none": "#!/bin/sh\n", "other": other, "open": `printf '\177ELF\001`, "octal": `printf '\177ELF\9'`} {
		require.NoError(t, os.WriteFile(dir+"/"+name, []byte(bad), 0o644))
		assert.Error(t, Native(dir+"/"+name, dir+"/"+name+".elf"), name)
	}
}

func TestRulesForSeveralUsers(t *testing.T) {
	if _, err := exec.LookPath("visudo"); err != nil {
		t.Skip("no sudo")
	}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(dir+"/src", append([]byte("\x7fELF"), make([]byte, 100)...), 0o755))
	p := Place{Helper: dir + "/bin/watch", Sudoers: dir}
	require.NoError(t, os.Mkdir(dir+"/bin", 0o755))
	require.NoError(t, p.put(dir+"/src", 1000))
	require.NoError(t, p.put(dir+"/src", 1001), "a second user, and an update")
	require.NoError(t, p.Remove(1000))
	assert.FileExists(t, p.Helper, "the other user still needs it")
	require.NoError(t, p.Remove(1001))
	assert.NoFileExists(t, p.Helper)
	require.NoError(t, p.Remove(1001), "nothing is left to remove")
	require.ErrorContains(t, onlyRootWrites(dir+"/none"), "no such file")
}

func TestInstallAndRemove(t *testing.T) {
	if !asroot.Run(t) {
		return
	}
	if _, err := exec.LookPath("visudo"); err != nil {
		t.Skip("no sudo")
	}
	dir, err := os.MkdirTemp("/usr/lib", "mfb-test-")
	require.NoError(t, err)
	defer os.RemoveAll(dir)
	require.NoError(t, os.Mkdir(dir+"/rules", 0o755))
	src := filepath.Join(dir, "src")
	require.NoError(t, os.WriteFile(src, append([]byte("\x7fELF"), make([]byte, 100)...), 0o755))
	p := Place{Helper: dir + "/bin/watch", Sudoers: dir + "/rules"}

	require.NoError(t, p.Install(src, 1000))
	require.NoError(t, p.Install(src, 1001), "a second user, and an update")
	rule, err := os.ReadFile(dir + "/rules/mcp-file-browser-1000")
	require.NoError(t, err)
	assert.Contains(t, string(rule), "#1000 ALL=(root) NOPASSWD: "+p.Helper+" watch-helper\n")
	left, err := os.ReadDir(p.Sudoers)
	require.NoError(t, err)
	assert.Len(t, left, 2)

	require.NoError(t, p.Remove(1000))
	assert.FileExists(t, p.Helper, "the other user still needs it")
	require.NoError(t, p.Remove(1001))
	assert.NoFileExists(t, p.Helper)
	require.NoError(t, p.Remove(1001), "nothing is left to remove")

	require.NoError(t, os.Chmod(dir, 0o777))
	require.ErrorContains(t, p.Install(src, 1000), "only root can write")
	assert.NoFileExists(t, p.Helper)
}
