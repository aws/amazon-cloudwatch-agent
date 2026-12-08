// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package envconfig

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

func TestMergeFileReplacesNonRegularFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	const targetContent = `{"KEY":"target-file"}`
	require.NoError(t, os.WriteFile(target, []byte(targetContent), 0o600))
	path := filepath.Join(dir, "env-config.json")
	require.NoError(t, os.Symlink(target, path))

	require.NoError(t, MergeFile(path, map[string]string{"CWAGENT_LOG_LEVEL": "INFO"}))

	b, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, targetContent, string(b))
	fi, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, fi.Mode().IsRegular())
	got, err := ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"CWAGENT_LOG_LEVEL": "INFO"}, got)
}

func TestMergeFileReplacesSpecialFile(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "ec")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "env.json")
	l, err := net.Listen("unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { l.Close() })

	require.NoError(t, MergeFile(path, map[string]string{"CWAGENT_LOG_LEVEL": "INFO"}))

	fi, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, fi.Mode().IsRegular())
	got, err := ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"CWAGENT_LOG_LEVEL": "INFO"}, got)
}

func TestMergeFileKeepsCustomValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env-config.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"MY_VAR":"x","CWAGENT_LOG_LEVEL":"DEBUG"}`), 0o600))
	require.NoError(t, MergeFile(path, map[string]string{"CWAGENT_LOG_LEVEL": "INFO"}))
	got, err := ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"MY_VAR": "x", "CWAGENT_LOG_LEVEL": "INFO"}, got)
}

func TestLoadFileIgnoresNonRegularFiles(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	require.NoError(t, os.WriteFile(target, []byte(`{"CWA_TEST_LOAD_IGNORED":"x"}`), 0o600))
	path := filepath.Join(dir, "env-config.json")

	require.NoError(t, os.Symlink(target, path))
	require.NoError(t, LoadFile(path))
	_, set := os.LookupEnv("CWA_TEST_LOAD_IGNORED")
	assert.False(t, set, "must not load variables through a link")

	require.NoError(t, os.Remove(path))
	require.NoError(t, syscall.Mkfifo(path, 0o644))
	done := make(chan error, 1)
	go func() { done <- LoadFile(path) }()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("LoadFile blocked on a FIFO")
	}

	require.NoError(t, os.Remove(path))
	require.NoError(t, os.WriteFile(path, []byte(`{"CWA_TEST_OK":"y"}`), 0o600))
	require.NoError(t, LoadFile(path))
	assert.Equal(t, "y", os.Getenv("CWA_TEST_OK"))
	os.Unsetenv("CWA_TEST_OK")
}
