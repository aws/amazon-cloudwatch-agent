// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package downloader

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-cloudwatch-agent/translator/config"
)

func TestRunDownloaderReplacesNonRegularTmp(t *testing.T) {
	base := t.TempDir()
	outputDir := filepath.Join(base, "amazon-cloudwatch-agent.d")
	require.NoError(t, os.Mkdir(outputDir, 0o755))
	target := filepath.Join(base, "target")
	require.NoError(t, os.WriteFile(target, []byte("root-owned\n"), 0o600))

	old := beforeTmpWrite
	beforeTmpWrite = func(p string) { require.NoError(t, os.Symlink(target, p)) }
	t.Cleanup(func() { beforeTmpWrite = old })

	require.NoError(t, RunDownloader("ec2", "default:otel", outputDir, "", "default", false))

	b, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "root-owned\n", string(b), "the target file must not be overwritten")
	tmp := filepath.Join(outputDir, "default_otel.tmp")
	fi, err := os.Lstat(tmp)
	require.NoError(t, err)
	assert.True(t, fi.Mode().IsRegular())
	expected, ok := config.DefaultJSONConfigFor("otel", false, false)
	require.True(t, ok)
	content, err := os.ReadFile(tmp)
	require.NoError(t, err)
	assert.JSONEq(t, expected, string(content))
}

func TestChmodGenerated(t *testing.T) {
	dir := t.TempDir()
	toml := filepath.Join(dir, "amazon-cloudwatch-agent.toml")
	yaml := filepath.Join(dir, "amazon-cloudwatch-agent.yaml")
	require.NoError(t, os.WriteFile(toml, []byte("a"), 0o600))
	require.NoError(t, os.Chmod(toml, 0o604))
	old := generatedPaths
	generatedPaths = func() []string { return []string{toml, yaml} }
	t.Cleanup(func() { generatedPaths = old })

	require.NoError(t, ChmodGenerated())
	fi, err := os.Stat(toml)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o664), fi.Mode().Perm())

	target := filepath.Join(dir, "target")
	require.NoError(t, os.WriteFile(target, []byte("t"), 0o600))
	require.NoError(t, os.Symlink(target, yaml))
	require.NoError(t, ChmodGenerated())
	fi, err = os.Stat(target)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm(), "the target keeps its mode")
}

func TestRunDownloaderFromFlagsChmodGenerated(t *testing.T) {
	dir := t.TempDir()
	toml := filepath.Join(dir, "amazon-cloudwatch-agent.toml")
	require.NoError(t, os.WriteFile(toml, []byte("a"), 0o600))
	require.NoError(t, os.Chmod(toml, 0o600))
	old := generatedPaths
	generatedPaths = func() []string { return []string{toml} }
	t.Cleanup(func() { generatedPaths = old })

	on := "true"
	require.NoError(t, RunDownloaderFromFlags(map[string]*string{"chmod-generated": &on}))
	fi, err := os.Stat(toml)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o660), fi.Mode().Perm())
}
