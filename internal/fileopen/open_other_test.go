// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build !linux && !windows

package fileopen

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func privilegedForTest(t *testing.T) {
	t.Helper()
	skipIfRoot(t)
	savedPrivileged, savedTrusted := isPrivileged, isTrustedOwner
	t.Cleanup(func() { isPrivileged, isTrustedOwner = savedPrivileged, savedTrusted })
	isPrivileged = func() bool { return true }
	isTrustedOwner = func(uid uint32) bool { return uid == 0 }
}

func otherOwnedFile(t *testing.T) string {
	t.Helper()
	const name = "/etc/hosts"
	info, err := os.Stat(name)
	if err != nil {
		t.Skipf("no file owned by another user: %v", err)
	}
	if uid, ok := ownerOf(info); !ok || uid == uint32(os.Getuid()) {
		t.Skipf("%s is owned by the test user", name)
	}
	return name
}

func TestOtherUnprivilegedFollowsLinks(t *testing.T) {
	saved := isPrivileged
	t.Cleanup(func() { isPrivileged = saved })
	isPrivileged = func() bool { return false }
	dir := tempDir(t)
	require.NoError(t, os.Symlink(otherOwnedFile(t), filepath.Join(dir, "other.log")))
	f, err := Open(filepath.Join(dir, "other.log"), Trusted)
	require.NoError(t, err)
	_ = f.Close()
	assert.NoError(t, Check(filepath.Join(dir, "other.log"), Trusted))
}

func TestOtherOwnerRule(t *testing.T) {
	privilegedForTest(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "app.log"), "line\n", 0o644)
	require.NoError(t, os.Symlink("app.log", filepath.Join(dir, "own.log")))
	f, err := Open(filepath.Join(dir, "own.log"), Trusted)
	require.NoError(t, err)
	assert.Equal(t, "line\n", readAll(t, f))
	assert.NoError(t, Check(filepath.Join(dir, "own.log"), Trusted))

	require.NoError(t, os.Symlink(otherOwnedFile(t), filepath.Join(dir, "other.log")))
	_, err = Open(filepath.Join(dir, "other.log"), Trusted)
	assertRefused(t, err, ReasonOwnerMismatch)
	assertRefused(t, Check(filepath.Join(dir, "other.log"), Trusted), ReasonOwnerMismatch)
}

func TestOtherNever(t *testing.T) {
	privilegedForTest(t)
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
		assertRefused(t, Check(filepath.Join(dir, name), Never), ReasonNever)
	}
}

func TestOtherRemove(t *testing.T) {
	privilegedForTest(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "real", "app.log"), "line\n", 0o644)
	require.NoError(t, os.Symlink("real", filepath.Join(dir, "logs")))
	assertRefused(t, Remove(filepath.Join(dir, "logs", "app.log"), Never), ReasonNever)
	assert.FileExists(t, filepath.Join(dir, "real", "app.log"))
	require.NoError(t, Remove(filepath.Join(dir, "real", "app.log"), Never))
	assert.NoFileExists(t, filepath.Join(dir, "real", "app.log"))
}

func TestOtherOtherFilesystem(t *testing.T) {
	privilegedForTest(t)
	saved := deviceOf
	t.Cleanup(func() { deviceOf = saved })
	deviceOf = func(info os.FileInfo) (uint64, bool) {
		dev, ok := saved(info)
		if info.Mode()&os.ModeSymlink != 0 {
			dev++
		}
		return dev, ok
	}
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "app.log"), "line\n", 0o644)
	require.NoError(t, os.Symlink("app.log", filepath.Join(dir, "own.log")))
	_, err := Open(filepath.Join(dir, "own.log"), Trusted)
	assertRefused(t, err, ReasonOtherFilesystem)
	assertRefused(t, Check(filepath.Join(dir, "own.log"), Trusted), ReasonOtherFilesystem)
	f, err := Open(filepath.Join(dir, "app.log"), Trusted)
	require.NoError(t, err)
	assert.Equal(t, "line\n", readAll(t, f))
}

func TestOtherLinkLimit(t *testing.T) {
	privilegedForTest(t)
	dir := tempDir(t)
	writeFile(t, filepath.Join(dir, "app.log"), "line\n", 0o644)
	prev := "app.log"
	for i := 1; i <= maxLinks+1; i++ {
		name := fmt.Sprintf("link%d", i)
		require.NoError(t, os.Symlink(prev, filepath.Join(dir, name)))
		prev = name
	}
	assert.NoError(t, Check(filepath.Join(dir, fmt.Sprintf("link%d", maxLinks)), Trusted))
	assert.ErrorIs(t, Check(filepath.Join(dir, fmt.Sprintf("link%d", maxLinks+1)), Trusted), syscall.ELOOP)
}
