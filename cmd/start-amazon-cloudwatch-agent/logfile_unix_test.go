// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenLauncherLogAppendsToExistingFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	require.NoError(t, os.WriteFile(target, []byte("ORIGINAL\n"), 0o600))
	logPath := filepath.Join(dir, "agent.log")

	t.Run("creates a missing file", func(t *testing.T) {
		f, err := openAppend(logPath, 0o600)
		require.NoError(t, err)
		_, _ = f.WriteString("one\n")
		require.NoError(t, f.Close())
		f, err = openAppend(logPath, 0o600)
		require.NoError(t, err)
		_, _ = f.WriteString("two\n")
		require.NoError(t, f.Close())
		b, _ := os.ReadFile(logPath)
		assert.Equal(t, "one\ntwo\n", string(b))
	})

	cases := map[string]func(t *testing.T, p string){
		"non-regular file": func(t *testing.T, p string) { require.NoError(t, os.Symlink(target, p)) },
		"broken target":    func(t *testing.T, p string) { require.NoError(t, os.Symlink(filepath.Join(dir, "nope"), p)) },
		"device target":    func(t *testing.T, p string) { require.NoError(t, os.Symlink("/dev/null", p)) },
		"multi-link file":  func(t *testing.T, p string) { require.NoError(t, os.Link(target, p)) },
		"pipe": func(t *testing.T, p string) {
			require.NoError(t, syscall.Mkfifo(p, 0o600))
		},
	}
	for name, place := range cases {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(dir, "case-"+name)
			place(t, p)
			before, _ := os.Lstat(p)
			f, err := openAppend(p, 0o600)
			require.Error(t, err)
			assert.ErrorIs(t, err, errNotRegular)
			assert.Nil(t, f)
			after, err := os.Lstat(p)
			require.NoError(t, err, "the entry must still be there")
			assert.Equal(t, before.Mode(), after.Mode(), "the entry must be unchanged")
			b, _ := os.ReadFile(target)
			assert.Equal(t, "ORIGINAL\n", string(b), "the target must be untouched")
		})
	}
}

func TestOpenLauncherLogUsesRegularFileOnly(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	require.NoError(t, os.WriteFile(target, []byte("ORIGINAL\n"), 0o600))
	logPath := filepath.Join(dir, "agent.log")
	require.NoError(t, os.Link(target, logPath))

	old := afterLogOpen
	afterLogOpen = func(p string) { require.NoError(t, os.Remove(p)) }
	t.Cleanup(func() { afterLogOpen = old })

	f, err := openAppend(logPath, 0o600)
	assert.ErrorIs(t, err, errNotRegular)
	assert.Nil(t, f)
	b, _ := os.ReadFile(target)
	assert.Equal(t, "ORIGINAL\n", string(b), "the other file must be untouched")
}
