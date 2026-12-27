// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-cloudwatch-agent/cfg/envconfig"
	"github.com/aws/amazon-cloudwatch-agent/internal/runasuser"
)

func cfg(user string) map[string]any {
	if user == "" {
		return map[string]any{"agent": map[string]any{}}
	}
	return map[string]any{"agent": map[string]any{"run_as_user": user}}
}

func setupLauncher(t *testing.T) (string, string) {
	base := t.TempDir()
	priv := filepath.Join(base, "priv")
	etc := filepath.Join(base, "etc")
	dDir := filepath.Join(etc, "amazon-cloudwatch-agent.d")
	require.NoError(t, os.MkdirAll(dDir, 0o755))
	t.Cleanup(runasuser.SetPathsForTest(priv, etc, os.Getuid()))
	for _, k := range []string{envconfig.CWAGENT_CONFIG_USER_SEEDED, envconfig.CWAGENT_CONFIG_USER_MISMATCH} {
		t.Setenv(k, "")
		require.NoError(t, os.Unsetenv(k))
	}
	return priv, dDir
}

func TestLauncherKeepsUserAfterConfigEdit(t *testing.T) {
	_, dDir := setupLauncher(t)
	frag := filepath.Join(dDir, "file_a.json")
	require.NoError(t, os.WriteFile(frag, []byte(`{"agent":{"run_as_user":"cwagent"}}`), 0o600))

	u, err := resolveRunAsUser(cfg("cwagent"))
	require.NoError(t, err)
	assert.Equal(t, "cwagent", u)

	require.NoError(t, os.WriteFile(frag, []byte(`{"agent":{}}`), 0o600))
	u, err = resolveRunAsUser(cfg(""))
	require.NoError(t, err)
	assert.Equal(t, "cwagent", u)

	require.NoError(t, os.WriteFile(filepath.Join(dDir, "file_z.json"), []byte(`{"agent":{"run_as_user":"root"}}`), 0o600))
	u, err = resolveRunAsUser(cfg("root"))
	require.NoError(t, err)
	assert.Equal(t, "cwagent", u)
}

func TestLauncherFirstStartNoKeyIsRoot(t *testing.T) {
	setupLauncher(t)
	u, err := resolveRunAsUser(cfg(""))
	require.NoError(t, err)
	assert.Equal(t, "root", u)
	p, err := runasuser.Read()
	require.NoError(t, err)
	assert.Empty(t, p.Entries)
}

func TestLauncherDoesNotStartWithInvalidFile(t *testing.T) {
	priv, _ := setupLauncher(t)
	require.NoError(t, os.MkdirAll(priv, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(priv, runasuser.FileName), []byte(`{"version":1,"entries":{"a":"cw`), 0o600))
	_, err := resolveRunAsUser(cfg(""))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "-a fetch-config -c file:<path>")
}

func TestLauncherConflictingRecordNamesRecovery(t *testing.T) {
	priv, _ := setupLauncher(t)
	require.NoError(t, os.MkdirAll(priv, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(priv, runasuser.FileName),
		[]byte(`{"version":1,"entries":{"amazon-cloudwatch-agent.d/file_a.json":"cwagent","amazon-cloudwatch-agent.d/file_b.json":"other"}}`), 0o600))
	_, err := resolveRunAsUser(cfg("cwagent"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conflicting users")
	assert.Contains(t, err.Error(), "-a fetch-config -c file:<path>")
}

func TestLauncherFirstStartWithDifferentUsersIsNotRecorded(t *testing.T) {
	priv, dDir := setupLauncher(t)
	require.NoError(t, os.WriteFile(filepath.Join(dDir, "file_a.json"), []byte(`{"agent":{"run_as_user":"cwagent"}}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dDir, "file_b.json"), []byte(`{"agent":{"run_as_user":"other"}}`), 0o600))

	_, err := resolveRunAsUser(cfg("cwagent"))
	require.Error(t, err)
	_, statErr := os.Lstat(filepath.Join(priv, runasuser.FileName))
	assert.True(t, os.IsNotExist(statErr))

	require.NoError(t, os.Remove(filepath.Join(dDir, "file_b.json")))
	u, err := resolveRunAsUser(cfg("cwagent"))
	require.NoError(t, err)
	assert.Equal(t, "cwagent", u)
}

func TestLauncherReportsSeedAndMismatch(t *testing.T) {
	_, dDir := setupLauncher(t)
	require.NoError(t, os.WriteFile(filepath.Join(dDir, "file_a.json"), []byte(`{"agent":{"run_as_user":"cwagent"}}`), 0o600))

	_, err := resolveRunAsUser(cfg("cwagent"))
	require.NoError(t, err)
	assert.Equal(t, "true", os.Getenv(envconfig.CWAGENT_CONFIG_USER_SEEDED))
	_, set := os.LookupEnv(envconfig.CWAGENT_CONFIG_USER_MISMATCH)
	assert.False(t, set)

	u, err := resolveRunAsUser(cfg("root"))
	require.NoError(t, err)
	assert.Equal(t, "cwagent", u)
	assert.Equal(t, "false", os.Getenv(envconfig.CWAGENT_CONFIG_USER_SEEDED))
	assert.Equal(t, "true", os.Getenv(envconfig.CWAGENT_CONFIG_USER_MISMATCH))

	u, err = resolveRunAsUser(cfg("cwagent"))
	require.NoError(t, err)
	assert.Equal(t, "cwagent", u)
	_, set = os.LookupEnv(envconfig.CWAGENT_CONFIG_USER_MISMATCH)
	assert.False(t, set)
}
