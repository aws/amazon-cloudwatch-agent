// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package downloader

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-cloudwatch-agent/internal/runasuser"
)

type userEnv struct {
	priv, etc, dDir string
}

func TestMain(m *testing.M) {
	base, err := os.MkdirTemp("", "downloader-user")
	if err != nil {
		panic(err)
	}
	restore := runasuser.SetPathsForTest(filepath.Join(base, "priv"), filepath.Join(base, "etc"), os.Getuid())
	code := m.Run()
	restore()
	os.RemoveAll(base)
	os.Exit(code)
}

func newUserEnv(t *testing.T, asRoot bool) *userEnv {
	t.Helper()
	base := t.TempDir()
	e := &userEnv{priv: filepath.Join(base, "priv"), etc: filepath.Join(base, "etc")}
	e.dDir = filepath.Join(e.etc, "amazon-cloudwatch-agent.d")
	require.NoError(t, os.MkdirAll(e.dDir, 0o755))
	t.Cleanup(runasuser.SetPathsForTest(e.priv, e.etc, os.Getuid()))
	old := geteuid
	if asRoot {
		geteuid = func() int { return 0 }
	} else {
		geteuid = func() int { return 1000 }
	}
	t.Cleanup(func() { geteuid = old })
	return e
}

func (e *userEnv) frag(t *testing.T, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(e.dDir, name), []byte(content), 0o600))
}

func recordedUser(t *testing.T) string {
	t.Helper()
	p, err := runasuser.Read()
	require.NoError(t, err)
	u, err := p.User()
	require.NoError(t, err)
	return u
}

func apply(t *testing.T, multiConfig, fragment, content string) {
	t.Helper()
	require.NoError(t, stageUser(multiConfig, fragment, content))
	require.NoError(t, RunUserAction("commit"))
}

const (
	withCW  = `{"agent":{"run_as_user":"cwagent"},"logs":{}}`
	without = `{"logs":{}}`
	asRoot  = `{"agent":{"run_as_user":"root"}}`
)

func TestUserFetchAppendRemove(t *testing.T) {
	newUserEnv(t, true)

	apply(t, "default", "file_a.json", withCW)
	assert.Equal(t, "cwagent", recordedUser(t))

	apply(t, "append", "file_b.json", without)
	assert.Equal(t, "cwagent", recordedUser(t), "appending an unrelated file keeps the user")

	apply(t, "append", "file_a.json", without)
	assert.Equal(t, "root", recordedUser(t), "same-name append without the key means root, as today")

	apply(t, "append", "file_a.json", withCW)
	assert.Equal(t, "cwagent", recordedUser(t))

	apply(t, "remove", "file_a.json", "")
	assert.Equal(t, "root", recordedUser(t), "removing the file that set it means root, as today")

	apply(t, "default", "file_c.json", withCW)
	apply(t, "default", "file_d.json", asRoot)
	assert.Equal(t, "root", recordedUser(t))

	apply(t, "default", "file_c.json", withCW)
	require.NoError(t, RunUserAction("remove-all"))
	assert.Equal(t, "root", recordedUser(t))
}

func TestUserYAMLFragment(t *testing.T) {
	newUserEnv(t, true)
	apply(t, "default", "file_a.json", withCW)
	apply(t, "append", "file_otel.yaml", "receivers: {}\n")
	assert.Equal(t, "cwagent", recordedUser(t))
	apply(t, "default", "file_otel.yaml", "receivers: {}\n")
	assert.Equal(t, "root", recordedUser(t))
}

func TestUserSeededBeforeFirstAppend(t *testing.T) {
	e := newUserEnv(t, true)
	e.frag(t, "file_a.json", withCW)
	apply(t, "append", "file_b.json", without)
	assert.Equal(t, "cwagent", recordedUser(t))

	apply(t, "remove", "file_a.json", "")
	assert.Equal(t, "root", recordedUser(t))
}

func TestUserSeededBeforeFirstRemoveAll(t *testing.T) {
	e := newUserEnv(t, true)
	e.frag(t, "file_a.json", withCW)
	require.NoError(t, os.WriteFile(filepath.Join(e.etc, runasuser.LegacyKey), []byte(withCW), 0o600))
	require.NoError(t, RunUserAction("remove-all"))
	assert.Equal(t, "cwagent", recordedUser(t), "legacy JSON file still applies after -c all")
}

func TestUserOwnerHintDroppedWhenRootChangesRunAsUser(t *testing.T) {
	newUserEnv(t, true)
	require.NoError(t, runasuser.Write(&runasuser.ConfigUser{
		Version:   1,
		Entries:   map[string]string{runasuser.FragmentPrefix + "file_a.json": "root"},
		OwnerHint: "cwagent",
	}))

	apply(t, "append", "file_b.json", without)
	assert.Equal(t, "cwagent", recordedUser(t), "a file without run_as_user keeps the hint")

	apply(t, "remove", "file_b.json", "")
	assert.Equal(t, "cwagent", recordedUser(t), "removing it again keeps the hint")

	apply(t, "remove", "file_a.json", "")
	assert.Equal(t, "root", recordedUser(t), "removing the file that set run_as_user means root, as today")
	p, err := runasuser.Read()
	require.NoError(t, err)
	assert.Empty(t, p.OwnerHint)
	assert.Empty(t, p.Entries)
}

func TestUserUsesDownloadedContentNotTmpFile(t *testing.T) {
	e := newUserEnv(t, true)
	require.NoError(t, stageUser("default", "file_a.json", withCW))
	e.frag(t, "file_a.json.tmp", without)
	e.frag(t, "file_a.json", without)
	require.NoError(t, RunUserAction("commit"))
	assert.Equal(t, "cwagent", recordedUser(t))
}

func TestUserFailedValidationKeepsFile(t *testing.T) {
	newUserEnv(t, true)
	apply(t, "default", "file_a.json", withCW)
	require.NoError(t, stageUser("default", "file_b.json", without))
	assert.Equal(t, "cwagent", recordedUser(t))
	require.NoError(t, stageUser("append", "file_c.json", without))
	require.NoError(t, RunUserAction("commit"))
	assert.Equal(t, "cwagent", recordedUser(t))
}

func TestUserInvalidJSONClearsStaged(t *testing.T) {
	newUserEnv(t, true)
	apply(t, "default", "file_a.json", withCW)
	require.NoError(t, stageUser("append", "file_x.json", without))
	require.NoError(t, stageUser("default", "file_b.json", `{"agent":`))
	_, err := runasuser.ReadStaged()
	assert.ErrorIs(t, err, runasuser.ErrNotExist)
	require.NoError(t, RunUserAction("commit"))
	assert.Equal(t, "cwagent", recordedUser(t))
}

func TestUserCommitWithoutStagedIsNoop(t *testing.T) {
	newUserEnv(t, true)
	require.NoError(t, RunUserAction("commit"))
	_, err := runasuser.Read()
	assert.ErrorIs(t, err, runasuser.ErrNotExist)
}

func TestUserCorruptFileRecoveredByFetch(t *testing.T) {
	e := newUserEnv(t, true)
	require.NoError(t, os.MkdirAll(e.priv, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(e.priv, runasuser.FileName), []byte("garbage"), 0o600))

	err := stageUser("append", "file_b.json", without)
	require.Error(t, err, "append can't build on an invalid file")
	assert.Contains(t, err.Error(), "-a fetch-config -c file:<path>")
	apply(t, "default", "file_a.json", withCW)
	assert.Equal(t, "cwagent", recordedUser(t))
}

func TestUserCorruptFileClearedByRemoveAll(t *testing.T) {
	e := newUserEnv(t, true)
	require.NoError(t, os.MkdirAll(e.priv, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(e.priv, runasuser.FileName), []byte("garbage"), 0o600))

	require.NoError(t, RunUserAction("remove-all"))
	assert.Equal(t, "root", recordedUser(t))
}

func TestUserCorruptFileRebuiltFromLegacyByRemoveAll(t *testing.T) {
	e := newUserEnv(t, true)
	require.NoError(t, os.MkdirAll(e.priv, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(e.priv, runasuser.FileName), []byte("garbage"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(e.etc, runasuser.LegacyKey), []byte(withCW), 0o600))

	require.NoError(t, RunUserAction("remove-all"))
	p, err := runasuser.Read()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{runasuser.LegacyKey: "cwagent"}, p.Entries)
	assert.Equal(t, "cwagent", recordedUser(t))
}

func TestUserCorruptFileWithInvalidLegacyClearedByRemoveAll(t *testing.T) {
	e := newUserEnv(t, true)
	require.NoError(t, os.MkdirAll(e.priv, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(e.priv, runasuser.FileName), []byte("garbage"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(e.etc, runasuser.LegacyKey), []byte(`{"agent":`), 0o600))

	require.NoError(t, RunUserAction("remove-all"))
	assert.Equal(t, "root", recordedUser(t))
}

func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	old := os.Stdout
	os.Stdout = w
	f()
	os.Stdout = old
	w.Close()
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	return buf.String()
}

func TestUserNonRootWarnsAndDoesNotChange(t *testing.T) {
	e := newUserEnv(t, true)
	apply(t, "default", "file_a.json", withCW)

	geteuid = func() int { return 1000 }
	out := captureStdout(t, func() {
		require.NoError(t, stageUser("default", "file_a.json", without))
		require.NoError(t, RunUserAction("commit"))
	})
	assert.Contains(t, out, `keeps running as "cwagent"`)
	assert.Contains(t, out, "sudo")
	assert.Equal(t, "cwagent", recordedUser(t))
	_, err := os.Stat(filepath.Join(e.priv, runasuser.StagedName))
	assert.True(t, os.IsNotExist(err))

	out = captureStdout(t, func() { require.NoError(t, stageUser("append", "file_b.json", without)) })
	assert.NotContains(t, out, "W!")

	out = captureStdout(t, func() { require.NoError(t, RunUserAction("remove-all")) })
	assert.Contains(t, out, `keeps running as "cwagent"`)
	assert.Equal(t, "cwagent", recordedUser(t))
}

func TestUserNonRootWithoutFileIsSilent(t *testing.T) {
	newUserEnv(t, false)
	out := captureStdout(t, func() { require.NoError(t, stageUser("default", "file_a.json", without)) })
	assert.NotContains(t, out, "W!")
	_, err := runasuser.Read()
	assert.ErrorIs(t, err, runasuser.ErrNotExist)
}

func TestUserFetchDoesNotReadOldFragments(t *testing.T) {
	e := newUserEnv(t, true)
	require.NoError(t, syscall.Mkfifo(filepath.Join(e.dDir, "file_old.json"), 0o644))
	done := make(chan error, 1)
	go func() {
		if err := stageUser("default", "file_new.json", withCW); err != nil {
			done <- err
			return
		}
		done <- RunUserAction("commit")
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("fetch-config blocked reading a fragment it replaces")
	}
	assert.Equal(t, "cwagent", recordedUser(t))
}
