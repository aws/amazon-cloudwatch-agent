// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package translatedconfig

import (
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const targetContent = "root-owned content\n"

type env struct {
	dir, path, target string
}

func newEnv(t *testing.T) env {
	t.Helper()
	base := t.TempDir()
	e := env{dir: filepath.Join(base, "etc"), target: filepath.Join(base, "target")}
	require.NoError(t, os.Mkdir(e.dir, 0o755))
	e.path = filepath.Join(e.dir, "amazon-cloudwatch-agent.yaml")
	require.NoError(t, os.WriteFile(e.target, []byte(targetContent), 0o600))
	return e
}

func (e env) assertTargetUntouched(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(e.target)
	require.NoError(t, err)
	assert.Equal(t, targetContent, string(b), "the link target must never be written")
}

func (e env) assertRegularWith(t *testing.T, content string) {
	t.Helper()
	fi, err := os.Lstat(e.path)
	require.NoError(t, err)
	assert.True(t, fi.Mode().IsRegular(), "path must now be a regular file, got %v", fi.Mode())
	assert.Equal(t, uint64(1), uint64(fi.Sys().(*syscall.Stat_t).Nlink))
	b, err := os.ReadFile(e.path)
	require.NoError(t, err)
	assert.Equal(t, content, string(b))
}

func TestWriteNewFile(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, WriteFile(e.path, []byte("a"), 0o644))
	e.assertRegularWith(t, "a")
}

func TestWriteExistingFileKeepsMode(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, os.WriteFile(e.path, []byte("old content that is longer"), 0o600))
	require.NoError(t, os.Chmod(e.path, 0o664))
	before, _ := os.Stat(e.path)
	require.NoError(t, WriteFile(e.path, []byte("new"), 0o644))
	e.assertRegularWith(t, "new")
	after, _ := os.Stat(e.path)
	assert.Equal(t, before.Mode(), after.Mode())
	assert.True(t, os.SameFile(before, after), "a regular file is written in place")
}

func TestWriteReplacesNonRegularFile(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, os.Symlink(e.target, e.path))
	require.NoError(t, WriteFile(e.path, []byte("generated"), 0o644))
	e.assertTargetUntouched(t)
	e.assertRegularWith(t, "generated")
}

func TestWriteReplacesMissingTarget(t *testing.T) {
	e := newEnv(t)
	target := filepath.Join(filepath.Dir(e.target), "does-not-exist-yet")
	require.NoError(t, os.Symlink(target, e.path))
	require.NoError(t, WriteFile(e.path, []byte("generated"), 0o644))
	_, err := os.Lstat(target)
	assert.True(t, os.IsNotExist(err), "must not create the link's target")
	e.assertRegularWith(t, "generated")
}

func TestWriteReplacesMultiLinkFile(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, os.Link(e.target, e.path))
	require.NoError(t, WriteFile(e.path, []byte("generated"), 0o644))
	e.assertTargetUntouched(t)
	e.assertRegularWith(t, "generated")
}

func TestWriteReplacesPipeWithoutBlocking(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, syscall.Mkfifo(e.path, 0o644))
	done := make(chan error, 1)
	go func() { done <- WriteFile(e.path, []byte("generated"), 0o644) }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("WriteFile blocked on a FIFO")
	}
	e.assertRegularWith(t, "generated")
}

func TestWriteDirectoryFailsLikeToday(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, os.Mkdir(e.path, 0o755))
	assert.Error(t, WriteFile(e.path, []byte("generated"), 0o644))
	fi, err := os.Lstat(e.path)
	require.NoError(t, err)
	assert.True(t, fi.IsDir())
	_, err = ReadFile(e.path)
	assert.Error(t, err)
	assert.NotErrorIs(t, err, ErrNotRegular)
}

func TestWriteUnwritableFileFailsLikeToday(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write a read-only file")
	}
	e := newEnv(t)
	require.NoError(t, os.WriteFile(e.path, []byte("existing"), 0o600))
	require.NoError(t, os.Chmod(e.path, 0o444))
	err := WriteFile(e.path, []byte("generated"), 0o644)
	assert.ErrorIs(t, err, os.ErrPermission)
	e.assertRegularWith(t, "existing")
	fi, err := os.Stat(e.path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o444), fi.Mode().Perm())
}

func TestWriteReplacesSpecialFile(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "tc")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	l, err := net.Listen("unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })
	require.NoError(t, WriteFile(path, []byte("generated"), 0o644))
	fi, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, fi.Mode().IsRegular())
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "generated", string(b))
}

func TestWriteRetriesOnConcurrentChange(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, os.Symlink(e.target, e.path))
	calls := 0
	old := beforeCreate
	beforeCreate = func(p string) {
		calls++
		if calls == 1 {
			require.NoError(t, os.Symlink(e.target, p))
		}
	}
	t.Cleanup(func() { beforeCreate = old })
	require.NoError(t, WriteFile(e.path, []byte("generated"), 0o644))
	assert.Equal(t, 2, calls)
	e.assertTargetUntouched(t)
	e.assertRegularWith(t, "generated")
}

func TestWriteGivesUpAfterRepeatedChanges(t *testing.T) {
	e := newEnv(t)
	old := beforeCreate
	beforeCreate = func(p string) { _ = os.Symlink(e.target, p) }
	t.Cleanup(func() { beforeCreate = old })
	err := WriteFile(e.path, []byte("generated"), 0o644)
	require.Error(t, err)
	e.assertTargetUntouched(t)
}

func TestReadFile(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, os.WriteFile(e.path, []byte(`{"A":"1"}`), 0o600))
	b, err := ReadFile(e.path)
	require.NoError(t, err)
	assert.Equal(t, `{"A":"1"}`, string(b))

	require.NoError(t, os.Remove(e.path))
	_, err = ReadFile(e.path)
	assert.ErrorIs(t, err, os.ErrNotExist)

	require.NoError(t, os.Symlink(e.target, e.path))
	_, err = ReadFile(e.path)
	assert.ErrorIs(t, err, ErrNotRegular)

	require.NoError(t, os.Remove(e.path))
	require.NoError(t, os.Link(e.target, e.path))
	_, err = ReadFile(e.path)
	assert.ErrorIs(t, err, ErrNotRegular)

	require.NoError(t, os.Remove(e.path))
	require.NoError(t, syscall.Mkfifo(e.path, 0o644))
	done := make(chan error, 1)
	go func() { _, err := ReadFile(e.path); done <- err }()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, ErrNotRegular)
	case <-time.After(5 * time.Second):
		t.Fatal("ReadFile blocked on a FIFO")
	}
}

func withAfterOpen(t *testing.T, hook func(string)) {
	old := afterOpen
	afterOpen = hook
	t.Cleanup(func() { afterOpen = old })
}

func TestWriteUsesTheOpenedFile(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, os.Link(e.target, e.path))
	withAfterOpen(t, func(p string) { require.NoError(t, os.Remove(p)) })
	require.NoError(t, WriteFile(e.path, []byte("generated"), 0o644))
	e.assertTargetUntouched(t)
	e.assertRegularWith(t, "generated")
}

func TestReadUsesTheOpenedFile(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, os.Link(e.target, e.path))
	withAfterOpen(t, func(p string) { require.NoError(t, os.Remove(p)) })
	b, err := ReadFile(e.path)
	assert.ErrorIs(t, err, ErrNotRegular)
	assert.Empty(t, b)
}

func TestReadRejectsNonRegularFile(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "tc")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	l, err := net.Listen("unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })
	_, err = ReadFile(path)
	assert.ErrorIs(t, err, ErrNotRegular)
}

func TestAddMode(t *testing.T) {
	modeOf := func(t *testing.T, p string) os.FileMode {
		fi, err := os.Lstat(p)
		require.NoError(t, err)
		return fi.Mode().Perm()
	}

	t.Run("regular file", func(t *testing.T) {
		e := newEnv(t)
		require.NoError(t, os.WriteFile(e.path, []byte("a"), 0o600))
		require.NoError(t, os.Chmod(e.path, 0o604))
		require.NoError(t, AddMode(e.path, 0o660))
		assert.Equal(t, os.FileMode(0o664), modeOf(t, e.path))
	})
	t.Run("missing file", func(t *testing.T) {
		e := newEnv(t)
		assert.NoError(t, AddMode(e.path, 0o660))
	})
	t.Run("non-regular file", func(t *testing.T) {
		e := newEnv(t)
		require.NoError(t, os.Symlink(e.target, e.path))
		require.NoError(t, AddMode(e.path, 0o660))
		assert.Equal(t, os.FileMode(0o600), modeOf(t, e.target))
	})
	t.Run("multi-link file", func(t *testing.T) {
		e := newEnv(t)
		require.NoError(t, os.Link(e.target, e.path))
		require.NoError(t, AddMode(e.path, 0o660))
		assert.Equal(t, os.FileMode(0o600), modeOf(t, e.target))
	})
	t.Run("entry replaced after open", func(t *testing.T) {
		e := newEnv(t)
		require.NoError(t, os.Link(e.target, e.path))
		withAfterOpen(t, func(p string) { require.NoError(t, os.Remove(p)) })
		require.NoError(t, AddMode(e.path, 0o660))
		assert.Equal(t, os.FileMode(0o600), modeOf(t, e.target))
	})
}
