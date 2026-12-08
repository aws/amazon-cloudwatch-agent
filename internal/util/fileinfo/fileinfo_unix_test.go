// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package fileinfo

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsSingleRegularFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, []byte("a"), 0o600))

	symlink := filepath.Join(dir, "symlink")
	require.NoError(t, os.Symlink(file, symlink))
	hardlinkDir := t.TempDir()
	multiLink := filepath.Join(hardlinkDir, "file")
	require.NoError(t, os.WriteFile(multiLink, []byte("b"), 0o600))
	require.NoError(t, os.Link(multiLink, filepath.Join(hardlinkDir, "link")))
	fifo := filepath.Join(dir, "fifo")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))

	cases := map[string]struct {
		path string
		want bool
	}{
		"regular file":     {file, true},
		"non-regular file": {symlink, false},
		"multi-link file":  {multiLink, false},
		"pipe":             {fifo, false},
		"directory":        {dir, false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fi, err := os.Lstat(tc.path)
			require.NoError(t, err)
			assert.Equal(t, tc.want, IsSingleRegularFile(fi))
		})
	}
}

func TestIsSameSingleRegularFile(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(t.TempDir(), "target")
	require.NoError(t, os.WriteFile(other, []byte("v"), 0o600))
	name := filepath.Join(dir, "a.log")
	require.NoError(t, os.Link(other, name))

	f, err := os.Open(name)
	require.NoError(t, err)
	defer f.Close()
	require.NoError(t, os.Remove(name))
	open, err := f.Stat()
	require.NoError(t, err)
	require.True(t, IsSingleRegularFile(open), "the descriptor alone looks like a single-link file")
	_, err = os.Lstat(name)
	require.ErrorIs(t, err, os.ErrNotExist)

	require.NoError(t, os.WriteFile(name, []byte("new"), 0o600))
	assert.False(t, IsSameSingleRegularFile(open, lstat(t, name)))

	require.NoError(t, os.Remove(name))
	require.NoError(t, os.Link(other, name))
	assert.False(t, IsSameSingleRegularFile(open, lstat(t, name)))

	plain := filepath.Join(dir, "plain.log")
	require.NoError(t, os.WriteFile(plain, []byte("p"), 0o600))
	g, err := os.Open(plain)
	require.NoError(t, err)
	defer g.Close()
	gi, err := g.Stat()
	require.NoError(t, err)
	assert.True(t, IsSameSingleRegularFile(gi, lstat(t, plain)))
}

func lstat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	fi, err := os.Lstat(path)
	require.NoError(t, err)
	return fi
}
