// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux

package fileopen

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

type policy struct {
	privileged   bool
	switchable   bool
	trustSelf    bool
	lookupErr    error
	ownerOpenErr error
	ownerOpens   int
}

func (p *policy) install(t *testing.T) {
	t.Helper()
	saved := []any{isPrivileged, canSwitchIdentity, lookupOwner, openAsOwner, isTrustedOwner}
	t.Cleanup(func() {
		isPrivileged = saved[0].(func() bool)
		canSwitchIdentity = saved[1].(func() bool)
		lookupOwner = saved[2].(func(uint32) (identity, error))
		openAsOwner = saved[3].(func(identity, string) (uint64, uint64, error))
		isTrustedOwner = saved[4].(func(uint32) bool)
	})
	isPrivileged = func() bool { return p.privileged }
	canSwitchIdentity = func() bool { return p.switchable }
	lookupOwner = func(uid uint32) (identity, error) {
		return identity{uid: int(uid)}, p.lookupErr
	}
	openAsOwner = func(_ identity, name string) (uint64, uint64, error) {
		p.ownerOpens++
		if p.ownerOpenErr != nil {
			return 0, 0, p.ownerOpenErr
		}
		fd, err := unix.Open(name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err != nil {
			return 0, 0, err
		}
		defer unix.Close(fd)
		var st unix.Stat_t
		err = unix.Fstat(fd, &st)
		return st.Dev, st.Ino, err
	}
	self := testID(t, os.Getuid())
	isTrustedOwner = func(uid uint32) bool { return uid == rootUID || (p.trustSelf && uid == self) }
}

func TestOpenNoLinks(t *testing.T) {
	(&policy{privileged: true, switchable: true}).install(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "app.log"), "line\n", 0o644)
	f, err := Open(filepath.Join(dir, "app.log"), Trusted)
	require.NoError(t, err)
	assert.Equal(t, "line\n", readAll(t, f))
	_, err = Open(filepath.Join(dir, "missing.log"), Trusted)
	assert.True(t, errors.Is(err, os.ErrNotExist))
	assert.NotErrorIs(t, err, ErrRefused)
}

func TestOpenTrustedOwnerLink(t *testing.T) {
	p := &policy{privileged: true, switchable: true, trustSelf: true}
	p.install(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "pods", "app", "0.log"), "pod\n", 0o644)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "containers"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(dir, "pods", "app", "0.log"), filepath.Join(dir, "containers", "app.log")))
	f, err := Open(filepath.Join(dir, "containers", "app.log"), Trusted)
	require.NoError(t, err)
	assert.Equal(t, "pod\n", readAll(t, f))
	assert.Zero(t, p.ownerOpens)
}

func TestOpenOwnerCanRead(t *testing.T) {
	skipIfRoot(t)
	p := &policy{privileged: true, switchable: true}
	p.install(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "releases", "v2", "app.log"), "v2\n", 0o644)
	require.NoError(t, os.Symlink("releases/v2", filepath.Join(dir, "current")))
	require.NoError(t, os.Symlink("app.log", filepath.Join(dir, "releases", "v2", "alias.log")))
	f, err := Open(filepath.Join(dir, "current", "alias.log"), Trusted)
	require.NoError(t, err)
	assert.Equal(t, "v2\n", readAll(t, f))
	assert.Equal(t, 1, p.ownerOpens)
}

func TestOpenOwnerCannotRead(t *testing.T) {
	skipIfRoot(t)
	(&policy{privileged: true, switchable: true}).install(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "secret"), "secret\n", 0o000)
	require.NoError(t, os.Symlink(filepath.Join(dir, "secret"), filepath.Join(dir, "app.log")))
	_, err := Open(filepath.Join(dir, "app.log"), Trusted)
	assertRefused(t, err, ReasonOwnerCannotRead)
	assert.Equal(t, os.Getuid(), err.(*RefusedError).Owner)
}

func TestOpenOtherFilesystem(t *testing.T) {
	skipIfRoot(t)
	p := &policy{privileged: true, switchable: true}
	p.install(t)
	dir := tempDir(t)
	require.NoError(t, os.Symlink("/proc/self/status", filepath.Join(dir, "status.log")))
	require.NoError(t, os.Symlink("/proc/self", filepath.Join(dir, "logs")))
	for _, name := range []string{"status.log", "logs/status"} {
		_, err := Open(filepath.Join(dir, name), Trusted)
		assertRefused(t, err, ReasonOtherFilesystem)
	}
	assert.Zero(t, p.ownerOpens)
}

func TestOpenCheckFailsClosed(t *testing.T) {
	skipIfRoot(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "app.log"), "line\n", 0o644)
	require.NoError(t, os.Symlink("app.log", filepath.Join(dir, "alias.log")))
	lookupErr := errors.New("invalid passwd entry")
	(&policy{privileged: true, switchable: true, lookupErr: lookupErr}).install(t)
	_, err := Open(filepath.Join(dir, "alias.log"), Trusted)
	assertRefused(t, err, ReasonCheckFailed)
	assert.ErrorIs(t, err, lookupErr)
	(&policy{privileged: true, switchable: true, ownerOpenErr: errIdentity}).install(t)
	_, err = Open(filepath.Join(dir, "alias.log"), Trusted)
	assertRefused(t, err, ReasonCheckFailed)
	assert.ErrorIs(t, err, errIdentity)
	f, err := Open(filepath.Join(dir, "app.log"), Trusted)
	require.NoError(t, err)
	assert.Equal(t, "line\n", readAll(t, f))
}

func TestOpenNoUserEntryUsesOwnerRule(t *testing.T) {
	skipIfRoot(t)
	lookupErrs := map[string]error{
		"NoPasswdFile": &os.PathError{Op: "open", Path: "/etc/passwd", Err: syscall.ENOENT},
		"UnknownUser":  user.UnknownUserIdError(os.Getuid()),
		"NoGroupFile":  fmt.Errorf("groups of uid %d: %w", os.Getuid(), &os.PathError{Op: "open", Path: "/etc/group", Err: syscall.ENOENT}),
	}
	for name, lookupErr := range lookupErrs {
		t.Run(name, func(t *testing.T) {
			t.Run("OwnerOwnsTarget", func(t *testing.T) {
				p := &policy{privileged: true, switchable: true, lookupErr: lookupErr}
				p.install(t)
				dir := tempDir(t)
				writeFile(t, filepath.Join(dir, "real", "app.log"), "line\n", 0o644)
				require.NoError(t, os.Symlink("real", filepath.Join(dir, "logs")))
				require.NoError(t, os.Symlink("app.log", filepath.Join(dir, "real", "alias.log")))
				for _, path := range []string{"logs/app.log", "real/alias.log", "logs/alias.log"} {
					f, err := Open(filepath.Join(dir, path), Trusted)
					require.NoError(t, err, path)
					assert.Equal(t, "line\n", readAll(t, f), path)
					assert.NoError(t, Check(filepath.Join(dir, path), Trusted), path)
				}
				require.NoError(t, Remove(filepath.Join(dir, "logs", "app.log"), Trusted))
				assert.NoFileExists(t, filepath.Join(dir, "real", "app.log"))
				assert.Zero(t, p.ownerOpens)
			})
			t.Run("OwnerDoesNotOwnTarget", func(t *testing.T) {
				(&policy{privileged: true, switchable: true, lookupErr: lookupErr}).install(t)
				dir := tempDir(t)
				other := "/etc/hostname"
				var dirStat, otherStat unix.Stat_t
				require.NoError(t, unix.Stat(dir, &dirStat))
				if err := unix.Stat(other, &otherStat); err != nil || otherStat.Dev != dirStat.Dev || otherStat.Uid == testID(t, os.Getuid()) {
					t.Skip("needs a file the test user does not own on the same filesystem as the temporary directory")
				}
				require.NoError(t, os.Symlink(other, filepath.Join(dir, "host.log")))
				_, err := Open(filepath.Join(dir, "host.log"), Trusted)
				assertRefused(t, err, ReasonOwnerMismatch)
				assert.Equal(t, os.Getuid(), err.(*RefusedError).Owner)
				assert.ErrorIs(t, err, lookupErr)
			})
		})
	}
}

func TestOpenOwnerRule(t *testing.T) {
	skipIfRoot(t)
	(&policy{privileged: true}).install(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "app.log"), "line\n", 0o644)
	require.NoError(t, os.Symlink("app.log", filepath.Join(dir, "alias.log")))
	f, err := Open(filepath.Join(dir, "alias.log"), Trusted)
	require.NoError(t, err)
	assert.Equal(t, "line\n", readAll(t, f))

	rootFile := "/etc/hostname"
	var dirStat, rootStat unix.Stat_t
	require.NoError(t, unix.Stat(dir, &dirStat))
	if err := unix.Stat(rootFile, &rootStat); err != nil || rootStat.Dev != dirStat.Dev || rootStat.Uid != rootUID {
		t.Skip("needs a root-owned file on the same filesystem as the temporary directory")
	}
	require.NoError(t, os.Symlink(rootFile, filepath.Join(dir, "host.log")))
	_, err = Open(filepath.Join(dir, "host.log"), Trusted)
	assertRefused(t, err, ReasonOwnerMismatch)
}

func TestCheck(t *testing.T) {
	skipIfRoot(t)
	p := &policy{privileged: true, switchable: true}
	p.install(t)
	dir := tempDir(t)
	fifo := filepath.Join(dir, "pipe")
	require.NoError(t, unix.Mkfifo(fifo, 0o600))
	require.NoError(t, os.Symlink("pipe", filepath.Join(dir, "pipe.log")))
	require.NoError(t, os.Symlink("/proc/self/status", filepath.Join(dir, "status.log")))
	assert.NoError(t, Check(fifo, Trusted))
	assert.NoError(t, Check(filepath.Join(dir, "pipe.log"), Trusted))
	assertRefused(t, Check(filepath.Join(dir, "status.log"), Trusted), ReasonOtherFilesystem)
	assertRefused(t, Check(filepath.Join(dir, "pipe.log"), Never), ReasonNever)
	assert.ErrorIs(t, Check(filepath.Join(dir, "missing.log"), Trusted), os.ErrNotExist)
	(&policy{}).install(t)
	assert.NoError(t, Check(filepath.Join(dir, "status.log"), Trusted))
	assertRefused(t, Check(filepath.Join(dir, "status.log"), Never), ReasonNever)
}

func TestOpenUnprivileged(t *testing.T) {
	p := &policy{}
	p.install(t)
	dir := tempDir(t)
	require.NoError(t, os.Symlink("/proc/self/status", filepath.Join(dir, "status.log")))
	f, err := Open(filepath.Join(dir, "status.log"), Trusted)
	require.NoError(t, err)
	assert.Contains(t, readAll(t, f), "Name:")
	_, err = Open(filepath.Join(dir, "status.log"), Never)
	assertRefused(t, err, ReasonNever)
}

func TestOpenNever(t *testing.T) {
	(&policy{privileged: true, switchable: true, trustSelf: true}).install(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "real", "app.log"), "line\n", 0o644)
	require.NoError(t, os.Symlink("real", filepath.Join(dir, "logs")))
	require.NoError(t, os.Symlink("app.log", filepath.Join(dir, "real", "alias.log")))
	f, err := Open(filepath.Join(dir, "real", "app.log"), Never)
	require.NoError(t, err)
	assert.Equal(t, "line\n", readAll(t, f))
	for _, name := range []string{"logs/app.log", "real/alias.log"} {
		_, err = Open(filepath.Join(dir, name), Never)
		assertRefused(t, err, ReasonNever)
		r, err := walk(filepath.Join(dir, name), true)
		assert.Nil(t, r)
		assertRefused(t, err, ReasonNever)
	}
}

func TestOpenLoop(t *testing.T) {
	(&policy{privileged: true, switchable: true, trustSelf: true}).install(t)
	dir := tempDir(t)
	require.NoError(t, os.Symlink("b", filepath.Join(dir, "a")))
	require.NoError(t, os.Symlink("a", filepath.Join(dir, "b")))
	_, err := Open(filepath.Join(dir, "a"), Trusted)
	assert.ErrorIs(t, err, syscall.ELOOP)
}

func TestOpenRelativeAndDotDot(t *testing.T) {
	(&policy{privileged: true, switchable: true, trustSelf: true}).install(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "a", "app.log"), "line\n", 0o644)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "b", "c"), 0o755))
	require.NoError(t, os.Symlink("../../a/app.log", filepath.Join(dir, "b", "c", "app.log")))
	f, err := Open(filepath.Join(dir, "b", "c", "app.log"), Trusted)
	require.NoError(t, err)
	assert.Equal(t, "line\n", readAll(t, f))
	t.Chdir(dir)
	f, err = Open("b/c/../c/app.log", Trusted)
	require.NoError(t, err)
	assert.Equal(t, "line\n", readAll(t, f))
}

func TestOpenFIFO(t *testing.T) {
	(&policy{privileged: true, switchable: true}).install(t)
	dir := tempDir(t)
	fifo := filepath.Join(dir, "pipe")
	require.NoError(t, unix.Mkfifo(fifo, 0o600))
	go func() {
		w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err == nil {
			_, _ = w.WriteString("piped\n")
			_ = w.Close()
		}
	}()
	f, err := Open(fifo, Trusted)
	require.NoError(t, err)
	flags, err := unix.FcntlInt(f.Fd(), unix.F_GETFL, 0)
	require.NoError(t, err)
	assert.NotZero(t, flags&unix.O_NONBLOCK)
	require.NoError(t, f.SetReadDeadline(time.Now().Add(10*time.Second)))
	assert.Equal(t, "piped\n", readAll(t, f))
}

func TestOpenNeverWalkFallback(t *testing.T) {
	(&policy{privileged: true, switchable: true}).install(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "app.log"), "line\n", 0o644)
	require.NoError(t, os.Symlink("app.log", filepath.Join(dir, "alias.log")))
	f, err := openWalked(filepath.Join(dir, "app.log"))
	require.NoError(t, err)
	assert.Equal(t, "line\n", readAll(t, f))
	_, err = openWalked(filepath.Join(dir, "alias.log"))
	assertRefused(t, err, ReasonNever)
}

func TestOpenReadsVerifiedFile(t *testing.T) {
	(&policy{privileged: true, switchable: true, trustSelf: true}).install(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "a.log"), "a\n", 0o644)
	writeFile(t, filepath.Join(dir, "b.log"), "b\n", 0o644)
	r, err := walk(filepath.Join(dir, "a.log"), false)
	require.NoError(t, err)
	defer r.close()
	require.NoError(t, os.Rename(filepath.Join(dir, "b.log"), filepath.Join(dir, "a.log")))
	_, err = r.openRead(filepath.Join(dir, "a.log"))
	assert.ErrorIs(t, err, errChanged)
}

func TestRemove(t *testing.T) {
	skipIfRoot(t)
	(&policy{privileged: true, switchable: true}).install(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "real", "app.log"), "line\n", 0o644)
	require.NoError(t, os.Symlink(filepath.Join(dir, "real", "app.log"), filepath.Join(dir, "real", "alias.log")))
	require.NoError(t, Remove(filepath.Join(dir, "real", "alias.log"), Trusted))
	assert.NoFileExists(t, filepath.Join(dir, "real", "alias.log"))
	assert.FileExists(t, filepath.Join(dir, "real", "app.log"))

	require.NoError(t, os.Symlink("/proc/self", filepath.Join(dir, "proc")))
	assertRefused(t, Remove(filepath.Join(dir, "proc", "status"), Trusted), ReasonOtherFilesystem)
	require.NoError(t, os.Symlink("real", filepath.Join(dir, "logs")))
	err := Remove(filepath.Join(dir, "logs", "app.log"), Never)
	assertRefused(t, err, ReasonNever)
	assert.FileExists(t, filepath.Join(dir, "real", "app.log"))
	require.NoError(t, Remove(filepath.Join(dir, "logs", "app.log"), Trusted))
	assert.NoFileExists(t, filepath.Join(dir, "real", "app.log"))
}

func swapOnOpen(t *testing.T, a, b string) *int {
	t.Helper()
	saved := afterWalk
	t.Cleanup(func() { afterWalk = saved })
	swaps := 0
	afterWalk = func() {
		swaps++
		tmp := a + ".swap"
		require.NoError(t, os.Rename(a, tmp))
		require.NoError(t, os.Rename(b, a))
		require.NoError(t, os.Rename(tmp, b))
	}
	return &swaps
}

func withoutOpenat2(t *testing.T, errno unix.Errno) *int {
	t.Helper()
	saved := openat2
	t.Cleanup(func() { openat2 = saved })
	calls := 0
	openat2 = func(int, string, *unix.OpenHow) (int, error) {
		calls++
		return -1, errno
	}
	return &calls
}

func TestOpenRetryLimit(t *testing.T) {
	(&policy{privileged: true, switchable: true}).install(t)
	dir := tempDir(t)
	a, b := filepath.Join(dir, "a.log"), filepath.Join(dir, "b.log")
	writeFile(t, a, "a\n", 0o644)
	writeFile(t, b, "b\n", 0o644)
	swaps := swapOnOpen(t, a, b)
	_, err := Open(a, Trusted)
	assertRefused(t, err, ReasonChanged)
	assert.Equal(t, maxAttempts, *swaps)
}

func TestOpenNeverWithoutOpenat2(t *testing.T) {
	(&policy{privileged: true, switchable: true}).install(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "real", "app.log"), "line\n", 0o644)
	require.NoError(t, os.Symlink("real", filepath.Join(dir, "logs")))
	require.NoError(t, os.Symlink("app.log", filepath.Join(dir, "real", "alias.log")))
	for _, errno := range []unix.Errno{unix.ENOSYS, unix.EPERM} {
		t.Run(unix.ErrnoName(errno), func(t *testing.T) {
			calls := withoutOpenat2(t, errno)
			f, err := Open(filepath.Join(dir, "real", "app.log"), Never)
			require.NoError(t, err)
			assert.Equal(t, "line\n", readAll(t, f))
			for _, name := range []string{"logs/app.log", "real/alias.log"} {
				_, err = Open(filepath.Join(dir, name), Never)
				assertRefused(t, err, ReasonNever)
			}
			assert.Equal(t, 3, *calls)
		})
	}
	t.Run("OtherError", func(t *testing.T) {
		withoutOpenat2(t, unix.EACCES)
		_, err := Open(filepath.Join(dir, "real", "app.log"), Never)
		var pathErr *os.PathError
		require.ErrorAs(t, err, &pathErr)
		assert.ErrorIs(t, err, unix.EACCES)
	})
}

func TestOpenNeverRetryLimit(t *testing.T) {
	(&policy{privileged: true, switchable: true}).install(t)
	withoutOpenat2(t, unix.ENOSYS)
	dir := tempDir(t)
	a, b := filepath.Join(dir, "a.log"), filepath.Join(dir, "b.log")
	writeFile(t, a, "a\n", 0o644)
	writeFile(t, b, "b\n", 0o644)
	swaps := swapOnOpen(t, a, b)
	_, err := Open(a, Never)
	assertRefused(t, err, ReasonChanged)
	assert.Equal(t, maxAttempts, *swaps)
}
