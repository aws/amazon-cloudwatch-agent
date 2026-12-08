// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build windows

package fileopen

import (
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func TestNeverWindows(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	require.NoError(t, os.Mkdir(realDir, 0o755))
	file := filepath.Join(realDir, "app.log")
	require.NoError(t, os.WriteFile(file, []byte("line\n"), 0o600))

	f, err := Open(file, Never)
	require.NoError(t, err)
	b, err := io.ReadAll(f)
	require.NoError(t, err)
	assert.Equal(t, "line\n", string(b))
	require.NoError(t, f.Close())
	assert.NoError(t, Check(file, Never))

	junction := filepath.Join(dir, "junction")
	require.NoError(t, exec.Command("cmd", "/c", "mklink", "/J", junction, realDir).Run())
	_, err = Open(filepath.Join(junction, "app.log"), Never)
	assert.ErrorIs(t, err, ErrRefused)
	assert.ErrorIs(t, Check(filepath.Join(junction, "app.log"), Never), ErrRefused)
	f, err = Open(filepath.Join(junction, "app.log"), Trusted)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

func TestNeverWindowsSymbolicLink(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	require.NoError(t, os.Mkdir(realDir, 0o755))
	file := filepath.Join(realDir, "app.log")
	require.NoError(t, os.WriteFile(file, []byte("line\n"), 0o600))
	link := filepath.Join(dir, "link.log")
	if err := os.Symlink(file, link); err != nil {
		t.Skipf("creating a symbolic link needs SeCreateSymbolicLinkPrivilege or Developer Mode: %v", err)
	}
	_, err := Open(link, Never)
	assert.ErrorIs(t, err, ErrRefused)
	dirLink := filepath.Join(dir, "link-dir")
	require.NoError(t, os.Symlink(realDir, dirLink))
	_, err = Open(filepath.Join(dirLink, "app.log"), Never)
	assert.ErrorIs(t, err, ErrRefused)
	assert.ErrorIs(t, Check(filepath.Join(dirLink, "app.log"), Never), ErrRefused)
}

func TestNeverWindowsChecksFileAccess(t *testing.T) {
	file := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(file, []byte("line\n"), 0o600))
	enableBackupPrivilege(t)
	setDACL(t, file, "D:P")
	t.Cleanup(func() { setDACL(t, file, "D:PAI(A;;FA;;;WD)") })

	p, err := windows.UTF16PtrFromString(file)
	require.NoError(t, err)
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Skipf("the process cannot use the backup privilege: %v", err)
	}
	require.NoError(t, windows.CloseHandle(h))

	_, err = Open(file, Never)
	assert.ErrorIs(t, err, windows.ERROR_ACCESS_DENIED)
	assert.ErrorIs(t, Check(file, Never), windows.ERROR_ACCESS_DENIED)
}

func TestNeverWindowsAttributeQueryError(t *testing.T) {
	logs := filepath.Join(t.TempDir(), "logs")
	require.NoError(t, os.Mkdir(logs, 0o755))
	file := filepath.Join(logs, "app.log")
	require.NoError(t, os.WriteFile(file, []byte("line\n"), 0o600))
	abs, err := filepath.Abs(file)
	require.NoError(t, err)
	components := len(strings.Split(strings.Trim(abs[len(filepath.VolumeName(abs)):], `\`), `\`))
	saved := nameSurrogate
	t.Cleanup(func() { nameSurrogate = saved })

	for name, failAt := range map[string]int{"Directory": components - 1, "File": components} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			nameSurrogate = func(h windows.Handle) (bool, error) {
				calls++
				if calls == failAt {
					return false, windows.ERROR_INVALID_FUNCTION
				}
				return saved(h)
			}
			_, err := Open(file, Never)
			assert.ErrorIs(t, err, windows.ERROR_INVALID_FUNCTION)
			assert.NotErrorIs(t, err, ErrRefused)
			assert.Equal(t, failAt, calls)
			nameSurrogate = saved
			require.NoError(t, os.Rename(logs, logs+".moved"), "a directory is still held")
			require.NoError(t, os.Rename(logs+".moved", logs))
		})
	}
}

func TestNeverWindowsOtherReparsePoints(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.log")
	require.NoError(t, os.WriteFile(plain, []byte("line\n"), 0o600))
	setReparseTag(t, plain, 0x00001234)
	f, err := Open(plain, Never)
	require.NoError(t, err)
	b, err := io.ReadAll(f)
	require.NoError(t, err)
	assert.Equal(t, "line\n", string(b))
	require.NoError(t, f.Close())

	surrogate := filepath.Join(dir, "surrogate.log")
	require.NoError(t, os.WriteFile(surrogate, []byte("line\n"), 0o600))
	setReparseTag(t, surrogate, nameSurrogateBit|0x00001234)
	_, err = Open(surrogate, Never)
	assert.ErrorIs(t, err, ErrRefused)
}

func TestNeverWindowsPathForms(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	require.NoError(t, os.Mkdir(realDir, 0o755))
	file := filepath.Join(realDir, "app.log")
	require.NoError(t, os.WriteFile(file, []byte("line\n"), 0o600))
	junction := filepath.Join(dir, "junction")
	require.NoError(t, exec.Command("cmd", "/c", "mklink", "/J", junction, realDir).Run())

	volume := filepath.VolumeName(dir)
	require.Len(t, volume, 2, "the test directory is not on a drive letter: %s", dir)
	share := volume[:1] + "$"
	forms := map[string]func(string) string{
		"Extended":    func(p string) string { return `\\?\` + p },
		"UNC":         func(p string) string { return `\\localhost\` + share + p[len(volume):] },
		"ExtendedUNC": func(p string) string { return `\\?\UNC\localhost\` + share + p[len(volume):] },
	}
	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			path := form(file)
			if _, err := os.Stat(path); err != nil {
				t.Skipf("%s is not reachable, the administrative share may be disabled: %v", path, err)
			}
			f, err := Open(path, Never)
			require.NoError(t, err)
			b, err := io.ReadAll(f)
			require.NoError(t, err)
			assert.Equal(t, "line\n", string(b))
			require.NoError(t, f.Close())
			_, err = Open(form(filepath.Join(junction, "app.log")), Never)
			assert.ErrorIs(t, err, ErrRefused)
		})
	}
}

func TestWalkVolume(t *testing.T) {
	for path, want := range map[string]string{
		`C:\logs\app.log`:                   `C:`,
		`\\?\C:\logs\app.log`:               `\\?\C:`,
		`\\server\share\logs\app.log`:       `\\server\share`,
		`\\.\UNC\server\share\logs\app.log`: `\\.\UNC\server\share`,
		`\\?\UNC\server\share\logs\app.log`: `\\?\UNC\server\share`,
		`\\?\unc\server\share`:              `\\?\unc\server\share`,
		`\\?\UNC\server`:                    `\\?\UNC\server`,
	} {
		assert.Equal(t, want, walkVolume(path), path)
	}
}

func enableBackupPrivilege(t *testing.T) {
	t.Helper()
	var token windows.Token
	require.NoError(t, windows.OpenProcessToken(windows.CurrentProcess(),
		windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token))
	t.Cleanup(func() { _ = token.Close() })
	name, err := windows.UTF16PtrFromString("SeBackupPrivilege")
	require.NoError(t, err)
	var luid windows.LUID
	require.NoError(t, windows.LookupPrivilegeValue(nil, name, &luid))
	enable := windows.Tokenprivileges{PrivilegeCount: 1}
	enable.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	var previous windows.Tokenprivileges
	var size uint32
	require.NoError(t, windows.AdjustTokenPrivileges(token, false, &enable, uint32(unsafe.Sizeof(previous)), &previous,
		&size))
	t.Cleanup(func() { _ = windows.AdjustTokenPrivileges(token, false, &previous, 0, nil, nil) })
}

func setDACL(t *testing.T, file, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	require.NoError(t, err)
	dacl, _, err := sd.DACL()
	require.NoError(t, err)
	require.NoError(t, windows.SetNamedSecurityInfo(file, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil))
}

func setReparseTag(t *testing.T, file string, tag uint32) {
	t.Helper()
	p, err := windows.UTF16PtrFromString(file)
	require.NoError(t, err)
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	require.NoError(t, err)
	defer windows.CloseHandle(h)
	buf := make([]byte, reparseHeaderLen)
	binary.LittleEndian.PutUint32(buf, tag)
	copy(buf[8:], "fileopen-test-gd")
	var n uint32
	if err := windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &buf[0], reparseHeaderLen, nil, 0, &n,
		nil); err != nil {
		t.Skipf("cannot set reparse tag %#x: %v", tag, err)
	}
	t.Cleanup(func() {
		h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			return
		}
		defer windows.CloseHandle(h)
		_ = windows.DeviceIoControl(h, windows.FSCTL_DELETE_REPARSE_POINT, &buf[0], reparseHeaderLen, nil, 0, &n, nil)
	})
}

func TestNeverWindowsKeepsFileShared(t *testing.T) {
	file := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(file, []byte("line\n"), 0o600))
	f, err := Open(file, Never)
	require.NoError(t, err)
	defer f.Close()
	require.NoError(t, os.Rename(file, file+".1"))
}

func TestNeverWindowsRemove(t *testing.T) {
	dir := t.TempDir()
	realDir := filepath.Join(dir, "real")
	require.NoError(t, os.Mkdir(realDir, 0o755))
	file := filepath.Join(realDir, "app.log")
	require.NoError(t, os.WriteFile(file, []byte("line\n"), 0o600))
	junction := filepath.Join(dir, "junction")
	require.NoError(t, exec.Command("cmd", "/c", "mklink", "/J", junction, realDir).Run())

	assert.ErrorIs(t, Remove(filepath.Join(junction, "app.log"), Never), ErrRefused)
	assert.FileExists(t, file)
	require.NoError(t, Remove(file, Never))
	assert.NoFileExists(t, file)
}

func TestNeverWindowsRemoveHoldsDirectories(t *testing.T) {
	dir := t.TempDir()
	logs := filepath.Join(dir, "logs")
	require.NoError(t, os.Mkdir(logs, 0o755))
	handles, err := walkNoLinks(filepath.Join(logs, "app"), dirAccess, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		dirFlags)
	require.ErrorIs(t, err, os.ErrNotExist)
	assert.Nil(t, handles)
	require.NoError(t, os.Mkdir(filepath.Join(logs, "app"), 0o755))
	handles, err = walkNoLinks(filepath.Join(logs, "app"), dirAccess, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		dirFlags)
	require.NoError(t, err)
	assert.Error(t, os.Rename(logs, logs+".moved"), "a held parent directory was renamed")
	assert.Error(t, os.Rename(filepath.Join(logs, "app"), filepath.Join(logs, "app.moved")),
		"a held directory was renamed")
	closeHandles(handles)
	assert.NoError(t, os.Rename(logs, logs+".moved"))
}

const reparseHeaderLen = 24
