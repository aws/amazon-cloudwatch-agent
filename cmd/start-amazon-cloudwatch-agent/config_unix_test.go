// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-cloudwatch-agent/internal/util/translatedconfig"
	"github.com/aws/amazon-cloudwatch-agent/tool/paths"
)

func captureLog(t *testing.T) *bytes.Buffer {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func TestPrintFileContents(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "other")
	require.NoError(t, os.WriteFile(other, []byte("OTHER-CONTENT"), 0o600))

	t.Run("regular file", func(t *testing.T) {
		buf := captureLog(t)
		p := filepath.Join(dir, "a.toml")
		require.NoError(t, os.WriteFile(p, []byte("[agent]\n"), 0o600))
		printFileContents(p)
		assert.Contains(t, buf.String(), "D! config [agent]")
	})

	t.Run("missing file", func(t *testing.T) {
		buf := captureLog(t)
		printFileContents(filepath.Join(dir, "missing.yaml"))
		assert.Empty(t, buf.String())
	})

	t.Run("non-regular file", func(t *testing.T) {
		buf := captureLog(t)
		p := filepath.Join(dir, "link.yaml")
		require.NoError(t, os.Symlink(other, p))
		printFileContents(p)
		assert.NotContains(t, buf.String(), "OTHER-CONTENT")
		assert.Contains(t, buf.String(), translatedconfig.ErrNotRegular.Error())
	})

	t.Run("multi-link file", func(t *testing.T) {
		buf := captureLog(t)
		p := filepath.Join(dir, "hard.yaml")
		require.NoError(t, os.Link(other, p))
		printFileContents(p)
		assert.NotContains(t, buf.String(), "OTHER-CONTENT")
	})

	t.Run("pipe", func(t *testing.T) {
		buf := captureLog(t)
		p := filepath.Join(dir, "fifo.yaml")
		require.NoError(t, syscall.Mkfifo(p, 0o644))
		printFileContents(p)
		assert.Contains(t, buf.String(), translatedconfig.ErrNotRegular.Error())
	})
}

func TestGetTOMLConfigMap(t *testing.T) {
	dir := t.TempDir()
	old := paths.TomlConfigPath
	t.Cleanup(func() { paths.TomlConfigPath = old })
	other := filepath.Join(dir, "other")
	require.NoError(t, os.WriteFile(other, []byte("[agent]\nrun_as_user = \"root\"\n"), 0o600))

	paths.TomlConfigPath = filepath.Join(dir, "a.toml")
	require.NoError(t, os.WriteFile(paths.TomlConfigPath, []byte("[agent]\nrun_as_user = \"cwagent\"\n"), 0o600))
	m, err := getTOMLConfigMap()
	require.NoError(t, err)
	assert.Equal(t, "cwagent", m["agent"].(map[string]any)["run_as_user"])

	paths.TomlConfigPath = filepath.Join(dir, "link.toml")
	require.NoError(t, os.Symlink(other, paths.TomlConfigPath))
	_, err = getTOMLConfigMap()
	assert.ErrorIs(t, err, translatedconfig.ErrNotRegular)

	paths.TomlConfigPath = filepath.Join(dir, "fifo.toml")
	require.NoError(t, syscall.Mkfifo(paths.TomlConfigPath, 0o644))
	_, err = getTOMLConfigMap()
	assert.ErrorIs(t, err, translatedconfig.ErrNotRegular)
}
