// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package logfile

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-cloudwatch-agent/extension/agenthealth/handler/stats/agent"
	"github.com/aws/amazon-cloudwatch-agent/internal/fileopen"
)

func TestLinkMode(t *testing.T) {
	for name, tc := range map[string]struct {
		entry, env string
		want       fileopen.Mode
		wantErr    bool
	}{
		"Defaults":          {want: fileopen.Trusted},
		"EntryNever":        {entry: "never", want: fileopen.Never},
		"EnvNever":          {env: "never", want: fileopen.Never},
		"EnvNeverWins":      {entry: "trusted", env: "never", want: fileopen.Never},
		"EntryNeverWins":    {entry: "never", env: "trusted", want: fileopen.Never},
		"InvalidEnvIgnored": {entry: "never", env: "always", want: fileopen.Never},
		"InvalidEntry":      {entry: "always", wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := linkMode(tc.entry, tc.env)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestFileConfigLinkModeFromEnv(t *testing.T) {
	t.Setenv("CWAGENT_FOLLOW_SYMLINKS", "never")
	config := FileConfig{FilePath: "/var/log/app.log"}
	require.NoError(t, config.init())
	assert.Equal(t, fileopen.Never, config.LinkMode)

	t.Setenv("CWAGENT_FOLLOW_SYMLINKS", "")
	config = FileConfig{FilePath: "/var/log/app.log", FollowSymlinks: "sometimes"}
	assert.Error(t, config.init())
}

func TestLinkCheckerCachesVerdicts(t *testing.T) {
	agent.UsageFlags().Reset()
	t.Cleanup(agent.UsageFlags().Reset)
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	require.NoError(t, os.WriteFile(path, []byte("a\n"), 0o600))
	info, err := os.Stat(path)
	require.NoError(t, err)

	calls := 0
	verdict := error(&fileopen.RefusedError{Path: path, Reason: fileopen.ReasonOwnerCannotRead, Owner: 1000})
	c := newLinkChecker()
	c.check = func(string, fileopen.Mode) error {
		calls++
		return verdict
	}

	c.startPass()
	assert.False(t, c.allowed(path, info, fileopen.Trusted))
	assert.False(t, c.allowed(path, info, fileopen.Trusted))
	assert.Equal(t, 1, calls)
	assert.True(t, agent.UsageFlags().IsSet(agent.FlagSymlinkDenied))
	assert.Len(t, c.warned, 1)

	assert.False(t, c.allowed(path, info, fileopen.Never))
	assert.Equal(t, 2, calls)

	require.NoError(t, os.Rename(path, path+".1"))
	require.NoError(t, os.WriteFile(path, []byte("b\n"), 0o600))
	replaced, err := os.Stat(path)
	require.NoError(t, err)
	verdict = nil
	assert.True(t, c.allowed(path, replaced, fileopen.Never))
	assert.Equal(t, 3, calls)
	assert.True(t, c.allowed(path, replaced, fileopen.Never))
	assert.Equal(t, 3, calls)

	c.startPass()
	c.startPass()
	assert.Empty(t, c.verdicts)
}

func TestLinkCheckerRechecksRefusals(t *testing.T) {
	agent.UsageFlags().Reset()
	t.Cleanup(agent.UsageFlags().Reset)
	path := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(path, []byte("a\n"), 0o600))
	info, err := os.Stat(path)
	require.NoError(t, err)
	calls := 0
	verdict := error(&fileopen.RefusedError{Path: path, Reason: fileopen.ReasonOwnerCannotRead, Owner: 1000})
	c := newLinkChecker()
	c.check = func(string, fileopen.Mode) error {
		calls++
		return verdict
	}
	for i := 0; i < refusalRecheckPasses; i++ {
		c.startPass()
		assert.False(t, c.allowed(path, info, fileopen.Trusted))
	}
	assert.Equal(t, 1, calls)
	verdict = nil
	c.startPass()
	assert.True(t, c.allowed(path, info, fileopen.Trusted))
	assert.Equal(t, 2, calls)
	for i := 0; i < 2*refusalRecheckPasses; i++ {
		c.startPass()
		assert.True(t, c.allowed(path, info, fileopen.Trusted))
	}
	assert.Equal(t, 2, calls)
	assert.Len(t, c.warned, 1)
}

func TestLinkCheckerOpenRefusalReplacesAllowedVerdict(t *testing.T) {
	agent.UsageFlags().Reset()
	t.Cleanup(agent.UsageFlags().Reset)
	path := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(path, []byte("a\n"), 0o600))
	info, err := os.Stat(path)
	require.NoError(t, err)
	calls := 0
	var verdict error
	c := newLinkChecker()
	c.check = func(string, fileopen.Mode) error {
		calls++
		return verdict
	}

	c.startPass()
	assert.True(t, c.allowed(path, info, fileopen.Trusted))
	verdict = &fileopen.RefusedError{Path: path, Reason: fileopen.ReasonOwnerCannotRead, Owner: 1000}
	c.report(path, verdict)
	assert.True(t, agent.UsageFlags().IsSet(agent.FlagSymlinkDenied))

	for i := 0; i < refusalRecheckPasses-1; i++ {
		c.startPass()
		assert.False(t, c.allowed(path, info, fileopen.Trusted))
	}
	assert.Equal(t, 1, calls)
	c.startPass()
	assert.False(t, c.allowed(path, info, fileopen.Trusted))
	assert.Equal(t, 2, calls)
	assert.Len(t, c.warned, 1)
}

func TestLinkCheckerOtherErrors(t *testing.T) {
	agent.UsageFlags().Reset()
	t.Cleanup(agent.UsageFlags().Reset)
	c := newLinkChecker()
	calls := 0
	c.check = func(string, fileopen.Mode) error {
		calls++
		return os.ErrNotExist
	}
	c.startPass()
	assert.False(t, c.allowed("/var/log/gone.log", nil, fileopen.Trusted))
	assert.False(t, c.allowed("/var/log/gone.log", nil, fileopen.Trusted))
	assert.Equal(t, 2, calls)
	assert.Empty(t, c.verdicts)
	assert.Empty(t, c.warned)
	assert.False(t, agent.UsageFlags().IsSet(agent.FlagSymlinkDenied))

	c.check = func(string, fileopen.Mode) error {
		calls++
		return syscall.EIO
	}
	assert.True(t, c.allowed("/var/log/broken.log", nil, fileopen.Trusted), "the open reports the error")
	assert.Equal(t, 3, calls)
	assert.Empty(t, c.verdicts)
	assert.Empty(t, c.warned)
	assert.False(t, agent.UsageFlags().IsSet(agent.FlagSymlinkDenied))

	c.report("/var/log/gone.log", errors.New("not a refusal"))
	assert.Empty(t, c.warned)
	c.report("/var/log/link.log", &fileopen.RefusedError{Path: "/var/log/link.log", Reason: fileopen.ReasonNever, Owner: -1})
	c.report("/var/log/link.log", &fileopen.RefusedError{Path: "/var/log/link.log", Reason: fileopen.ReasonNever, Owner: -1})
	assert.Len(t, c.warned, 1)
	assert.True(t, agent.UsageFlags().IsSet(agent.FlagSymlinkDenied))
}

func TestTargetFilesSkipRefusedLink(t *testing.T) {
	agent.UsageFlags().Reset()
	t.Cleanup(agent.UsageFlags().Reset)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	logs := filepath.Join(dir, "logs")
	other := filepath.Join(dir, "other")
	require.NoError(t, os.MkdirAll(logs, 0o755))
	require.NoError(t, os.MkdirAll(other, 0o755))
	realLog := filepath.Join(logs, "real.log")
	require.NoError(t, os.WriteFile(realLog, []byte("old\n"), 0o600))
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(realLog, old, old))
	require.NoError(t, os.WriteFile(filepath.Join(other, "new.log"), []byte("new\n"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(other, "new.log"), filepath.Join(logs, "link.log")))

	plugin := NewLogFile()
	for mode, want := range map[string]string{"trusted": filepath.Join(logs, "link.log"), "never": realLog} {
		config := &FileConfig{FilePath: filepath.Join(logs, "*.log"), FollowSymlinks: mode}
		require.NoError(t, config.init())
		plugin.linkPolicy().startPass()
		got, err := plugin.getTargetFiles(config)
		require.NoError(t, err)
		assert.Equal(t, []string{want}, got, mode)
	}
	assert.True(t, agent.UsageFlags().IsSet(agent.FlagSymlinkDenied))
}

func TestTargetFilesCheckError(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	older := filepath.Join(dir, "older.log")
	newest := filepath.Join(dir, "newest.log")
	require.NoError(t, os.WriteFile(older, []byte("old\n"), 0o600))
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(older, old, old))
	require.NoError(t, os.WriteFile(newest, []byte("new\n"), 0o600))

	for checkErr, want := range map[error]string{syscall.EIO: newest, os.ErrNotExist: older} {
		plugin := NewLogFile()
		plugin.linkPolicy().check = func(name string, mode fileopen.Mode) error {
			if name == newest {
				return checkErr
			}
			return fileopen.Check(name, mode)
		}
		config := &FileConfig{FilePath: filepath.Join(dir, "*.log")}
		require.NoError(t, config.init())
		plugin.linkPolicy().startPass()
		got, err := plugin.getTargetFiles(config)
		require.NoError(t, err)
		assert.Equal(t, []string{want}, got, checkErr)
	}
}
