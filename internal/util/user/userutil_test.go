// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build !windows
// +build !windows

package user

import (
	"net"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type MockChowner struct {
	chowns []chownEvent
}

type chownEvent struct {
	path     string
	uid, gid int
}

func (c *MockChowner) Chown(path string, uid, gid int) error {
	c.chowns = append(c.chowns, chownEvent{path, uid, gid})
	return nil
}

func TestChangeFileOwner(t *testing.T) {
	base, err := os.MkdirTemp("", "testChown")
	if err != nil {
		t.Fatalf("failed to crate temp test folder: %v", err)
	}
	defer os.RemoveAll(base) // Post test clean up

	// Override the agent dirs
	agentLogDir = filepath.Join(base, "logs")
	agentVarDir = filepath.Join(base, "var")
	agentEtcDir = filepath.Join(base, "etc")

	linkedTo := filepath.Join(base, "file-to-be-linked-to.txt")
	createFile(t, linkedTo, 0644)

	// etc
	createFile(t, filepath.Join(agentEtcDir, "amazon-cloudwatch-agent.json"), 0644)
	createFile(t, filepath.Join(agentEtcDir, "amazon-cloudwatch-agent.toml"), 0644)
	createFile(t, filepath.Join(agentEtcDir, "common-config.toml"), 0644)
	createFile(t, filepath.Join(agentEtcDir, "amazon-cloudwatch-agent.d/default.json"), 0644)

	// var
	createFile(t, filepath.Join(agentVarDir, "some-file-in-var"), 0644)

	// Log files
	createFile(t, filepath.Join(agentLogDir, "amazon-cloudwatch-agent.log"), 0644)
	createFile(t, filepath.Join(agentLogDir, "state/statefile"), 0644)

	// Files that should be excluded
	createFile(t, filepath.Join(agentLogDir, "anyone-can-write.log"), 0666)
	createFile(t, filepath.Join(agentLogDir, "suid-file.log"), 0644|os.ModeSetuid)
	/*
		There is an issue in ibuild where g is not being set by chmod
		Add this line back to the test when there is a solution
		This commit does not have to be added to the open source cw agent test
		createFile(t, filepath.Join(agentLogDir, "sgid-file.log"), 0644|os.ModeSetgid)
	*/
	createFile(t, filepath.Join(agentLogDir, "suid-and-sgid-file.log"), 0644|os.ModeSetuid|os.ModeSetgid)
	createFile(t, filepath.Join(agentLogDir, "owner-executable.log"), 0744)
	createFile(t, filepath.Join(agentLogDir, "group-executable.log"), 0654)
	createFile(t, filepath.Join(agentLogDir, "other-executable.log"), 0645)
	createFile(t, filepath.Join(agentLogDir, "all-executable.log"), 0755)
	makeLink(t, linkedTo, filepath.Join(agentLogDir, "other-file"))

	// Call changeFileOwner
	var mc MockChowner
	chown = mc.Chown
	chownIn = func(_ *os.File, dir, path string, uid, gid int) error {
		return mc.Chown(filepath.Join(dir, path), uid, gid)
	}
	const someUid, someGid = 1111, 9999
	changeFileOwner(someUid, someGid)

	expected := []chownEvent{
		{filepath.Join(base, "logs"), someUid, someGid},
		{filepath.Join(base, "logs/amazon-cloudwatch-agent.log"), someUid, someGid},
		{filepath.Join(base, "logs/state"), someUid, someGid},
		{filepath.Join(base, "logs/state/statefile"), someUid, someGid},
		{filepath.Join(base, "etc"), someUid, someGid},
		{filepath.Join(base, "etc/amazon-cloudwatch-agent.d"), someUid, someGid},
		{filepath.Join(base, "etc/amazon-cloudwatch-agent.d/default.json"), someUid, someGid},
		{filepath.Join(base, "etc/amazon-cloudwatch-agent.json"), someUid, someGid},
		{filepath.Join(base, "etc/amazon-cloudwatch-agent.toml"), someUid, someGid},
		{filepath.Join(base, "etc/common-config.toml"), someUid, someGid},
		{filepath.Join(base, "var"), someUid, someGid},
		{filepath.Join(base, "var/some-file-in-var"), someUid, someGid},
	}

	if !reflect.DeepEqual(mc.chowns, expected) {
		t.Errorf("wrong files has been changed ownership, expecting\n%v\n\n but got\n%v", expected, mc.chowns)
	}
}

func mkdir(t *testing.T, path string) {
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatalf("failed to create dir %v: %v", path, err)
	}
}

func createFile(t *testing.T, path string, mode os.FileMode) {
	dir, _ := filepath.Split(path)
	mkdir(t, dir)
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("failed to create file %v: %v", path, err)
	}
	f.Close()

	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("failed to change file mode of %v to mode %o: %v", path, mode, err)
	}
}

func makeLink(t *testing.T, from, to string) {
	if err := os.Symlink(from, to); err != nil {
		t.Fatalf("failed to link %v to %v: %v", from, to, err)
	}
}

func TestChangeUserUnknownUserFails(t *testing.T) {
	name, err := ChangeUser("no-such-user-for-cwa-test")
	require.Error(t, err)
	assert.NotEqual(t, "root", name, "must not report root for an unknown user")
}

func ownerOf(t *testing.T, path string) int {
	t.Helper()
	fi, err := os.Lstat(path)
	require.NoError(t, err)
	return int(fi.Sys().(*syscall.Stat_t).Uid)
}

func restoreHooks(t *testing.T) {
	oldBefore, oldIn, oldAfterOpen := beforeChown, chownIn, afterOpen
	t.Cleanup(func() { beforeChown, chownIn, afterOpen = oldBefore, oldIn, oldAfterOpen })
}

func TestChownTreeSkipsNonRegularEntry(t *testing.T) {
	restoreHooks(t)
	base := t.TempDir()
	realDir := filepath.Join(base, "real-logs")
	createFile(t, filepath.Join(realDir, "a.log"), 0644)
	link := filepath.Join(base, "logs")
	makeLink(t, realDir, link)

	var mc MockChowner
	chownIn = func(_ *os.File, dir, path string, uid, gid int) error {
		return mc.Chown(filepath.Join(dir, path), uid, gid)
	}
	chown = mc.Chown
	require.NoError(t, chownRecursive(1, 1, link))
	assert.Empty(t, mc.chowns)
}

func TestChownTreeChangesOwner(t *testing.T) {
	restoreHooks(t)
	base := t.TempDir()
	dir := filepath.Join(base, "logs")
	createFile(t, filepath.Join(dir, "state", "f"), 0644)
	createFile(t, filepath.Join(dir, "exec"), 0755)
	other := filepath.Join(base, "other")
	createFile(t, other, 0644)
	makeLink(t, other, filepath.Join(dir, "link"))
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "fifo"), 0644))

	var seen []string
	chownIn = func(f *os.File, _ string, path string, uid, gid int) error {
		seen = append(seen, path)
		return f.Chown(uid, gid)
	}
	require.NoError(t, chownRecursive(os.Getuid(), os.Getgid(), dir))
	assert.Equal(t, []string{".", "state", "state/f"}, seen)
}

func TestChownTreeSkipsMultiLinkFile(t *testing.T) {
	restoreHooks(t)
	base := t.TempDir()
	dir := filepath.Join(base, "logs")
	createFile(t, filepath.Join(dir, "own.log"), 0644)
	other := filepath.Join(base, "target")
	createFile(t, other, 0644)
	require.NoError(t, os.Link(other, filepath.Join(dir, "extra.log")))

	var seen []string
	chownIn = func(f *os.File, _ string, path string, uid, gid int) error {
		seen = append(seen, path)
		return f.Chown(uid, gid)
	}
	require.NoError(t, chownRecursive(os.Getuid(), os.Getgid(), dir))
	assert.Equal(t, []string{".", "own.log"}, seen, "the extra entry must be skipped")

	assert.True(t, skipChownInfo(lstat(t, filepath.Join(dir, "extra.log"))))
	assert.False(t, skipChownInfo(lstat(t, filepath.Join(dir, "own.log"))))
}

func TestChownTreeSkipsTopLevelMultiLinkFile(t *testing.T) {
	restoreHooks(t)
	base := t.TempDir()
	other := filepath.Join(base, "target")
	createFile(t, other, 0644)
	top := filepath.Join(base, "logs")
	require.NoError(t, os.Link(other, top))

	var mc MockChowner
	chown = mc.Chown
	require.NoError(t, chownRecursive(1, 1, top))
	assert.Empty(t, mc.chowns)
}

func lstat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	fi, err := os.Lstat(path)
	require.NoError(t, err)
	return fi
}

func requireRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to observe ownership changes")
	}
}

type changeCase struct {
	name    string
	target  string
	build   func(t *testing.T, dir, other string)
	replace func(t *testing.T, dir, other string)
}

var changeCases = []changeCase{
	{
		name:   "directory replaced mid-walk",
		target: "state",
		build: func(t *testing.T, dir, _ string) {
			createFile(t, filepath.Join(dir, "state", "f"), 0644)
		},
		replace: func(t *testing.T, dir, other string) {
			require.NoError(t, os.RemoveAll(filepath.Join(dir, "state")))
			require.NoError(t, os.Symlink(other, filepath.Join(dir, "state")))
		},
	},
	{
		name:   "file replaced mid-walk",
		target: "a.log",
		build: func(t *testing.T, dir, _ string) {
			createFile(t, filepath.Join(dir, "a.log"), 0644)
		},
		replace: func(t *testing.T, dir, other string) {
			require.NoError(t, os.Remove(filepath.Join(dir, "a.log")))
			require.NoError(t, os.Symlink(filepath.Join(other, "file"), filepath.Join(dir, "a.log")))
		},
	},
}

func runReplace(t *testing.T, rc changeCase) (int, int, error) {
	restoreHooks(t)
	base := t.TempDir()
	require.NoError(t, os.Chmod(base, 0755))
	dir := filepath.Join(base, "logs")
	other := filepath.Join(base, "other")
	createFile(t, filepath.Join(other, "file"), 0600)
	rc.build(t, dir, other)

	target := filepath.Join(dir, rc.target)
	beforeChown = func(p string) {
		if p == target {
			rc.replace(t, dir, other)
		}
	}
	chownIn = func(f *os.File, _ string, _ string, uid, gid int) error {
		return f.Chown(uid, gid)
	}
	const otherUID = 4242
	err := chownRecursive(otherUID, otherUID, dir)
	return ownerOf(t, other), ownerOf(t, filepath.Join(other, "file")), err
}

func TestChownTreeScopedToDirectory(t *testing.T) {
	requireRoot(t)
	for _, rc := range changeCases {
		t.Run(rc.name, func(t *testing.T) {
			d, s, err := runReplace(t, rc)
			assert.Equal(t, 0, d, "other dir owner changed")
			assert.Equal(t, 0, s, "other file owner changed")
			assert.NoError(t, err, "a replaced entry is skipped, not a walk failure")
		})
	}
}

var multiLinkCase = changeCase{
	name:   "file replaced with a multi-link entry",
	target: "a.log",
	build: func(t *testing.T, dir, _ string) {
		createFile(t, filepath.Join(dir, "a.log"), 0644)
	},
	replace: func(t *testing.T, dir, other string) {
		require.NoError(t, os.Remove(filepath.Join(dir, "a.log")))
		require.NoError(t, os.Link(filepath.Join(other, "file"), filepath.Join(dir, "a.log")))
	},
}

func TestChownTreeSkipsConcurrentlyChangedEntry(t *testing.T) {
	requireRoot(t)
	d, s, err := runReplace(t, multiLinkCase)
	assert.Equal(t, 0, d, "other dir owner changed")
	assert.Equal(t, 0, s, "other file owner changed")
	t.Logf("walk result: %v", err)
}

func TestChownTreeSkipsRemovedEntry(t *testing.T) {
	restoreHooks(t)
	base := t.TempDir()
	dir := filepath.Join(base, "logs")
	createFile(t, filepath.Join(dir, "a.log"), 0644)
	target := filepath.Join(base, "target")
	createFile(t, target, 0644)
	targetIno := lstat(t, target).Sys().(*syscall.Stat_t).Ino
	name := filepath.Join(dir, "a.log")

	beforeChown = func(p string) {
		if p == name {
			require.NoError(t, os.Remove(name))
			require.NoError(t, os.Link(target, name))
		}
	}
	afterOpen = func(p string) {
		if p == name {
			require.NoError(t, os.Remove(name))
		}
	}
	var seen []string
	chownIn = func(f *os.File, _ string, path string, _, _ int) error {
		fi, err := f.Stat()
		require.NoError(t, err)
		assert.NotEqual(t, targetIno, fi.Sys().(*syscall.Stat_t).Ino, "the other file owner changed")
		seen = append(seen, path)
		return nil
	}
	require.NoError(t, chownRecursive(os.Getuid(), os.Getgid(), dir))
	assert.Equal(t, []string{"."}, seen)
}

func TestChownTreeSkipsChangedEntry(t *testing.T) {
	cases := []struct {
		name    string
		target  string
		build   func(t *testing.T, dir string)
		replace func(t *testing.T, dir, other string)
		want    []string
	}{
		{
			name:   "file replaced with a link entry",
			target: "a.log",
			build:  func(t *testing.T, dir string) { createFile(t, filepath.Join(dir, "a.log"), 0644) },
			replace: func(t *testing.T, dir, other string) {
				require.NoError(t, os.Remove(filepath.Join(dir, "a.log")))
				require.NoError(t, os.Symlink(filepath.Join(other, "file"), filepath.Join(dir, "a.log")))
			},
			want: []string{".", "b.log"},
		},
		{
			name:   "file replaced with a broken link",
			target: "a.log",
			build:  func(t *testing.T, dir string) { createFile(t, filepath.Join(dir, "a.log"), 0644) },
			replace: func(t *testing.T, dir, other string) {
				require.NoError(t, os.Remove(filepath.Join(dir, "a.log")))
				require.NoError(t, os.Symlink(filepath.Join(other, "missing"), filepath.Join(dir, "a.log")))
			},
			want: []string{".", "b.log"},
		},
		{
			name:   "folder replaced with a link",
			target: "state",
			build:  func(t *testing.T, dir string) { createFile(t, filepath.Join(dir, "state", "f"), 0644) },
			replace: func(t *testing.T, dir, other string) {
				require.NoError(t, os.RemoveAll(filepath.Join(dir, "state")))
				require.NoError(t, os.Symlink(other, filepath.Join(dir, "state")))
			},
			want: []string{".", "b.log"},
		},
		{
			name:   "parent folder replaced mid-walk",
			target: "state/f",
			build:  func(t *testing.T, dir string) { createFile(t, filepath.Join(dir, "state", "f"), 0644) },
			replace: func(t *testing.T, dir, other string) {
				require.NoError(t, os.RemoveAll(filepath.Join(dir, "state")))
				require.NoError(t, os.Symlink(other, filepath.Join(dir, "state")))
			},
			want: []string{".", "b.log", "state"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			restoreHooks(t)
			base := t.TempDir()
			dir := filepath.Join(base, "logs")
			other := filepath.Join(base, "other")
			createFile(t, filepath.Join(other, "file"), 0644)
			createFile(t, filepath.Join(dir, "b.log"), 0644)
			tc.build(t, dir)
			target := filepath.Join(dir, tc.target)
			beforeChown = func(p string) {
				if p == target {
					tc.replace(t, dir, other)
				}
			}
			var seen []string
			chownIn = func(_ *os.File, _ string, path string, _, _ int) error {
				seen = append(seen, path)
				return nil
			}
			require.NoError(t, chownRecursive(os.Getuid(), os.Getgid(), dir))
			assert.Equal(t, tc.want, seen)
		})
	}
}

func TestSkipChownInfoTypes(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "logs")
	createFile(t, filepath.Join(dir, "plain.log"), 0644)
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "fifo"), 0644))
	require.NoError(t, os.Link(filepath.Join(dir, "fifo"), filepath.Join(dir, "fifo-link")))
	sock := filepath.Join(dir, "sock")
	l, err := net.Listen("unix", sock)
	require.NoError(t, err)
	defer l.Close()

	assert.False(t, skipChownInfo(lstat(t, dir)), "a directory is chowned")
	assert.False(t, skipChownInfo(lstat(t, filepath.Join(dir, "plain.log"))), "a single-link regular file is chowned")
	assert.True(t, skipChownInfo(lstat(t, filepath.Join(dir, "fifo"))), "a pipe keeps its owner")
	assert.True(t, skipChownInfo(lstat(t, filepath.Join(dir, "fifo-link"))), "a multi-link pipe keeps its owner")
	assert.True(t, skipChownInfo(lstat(t, sock)), "a socket keeps its owner")
}

func TestChownTreeSkipsNonRegularFiles(t *testing.T) {
	restoreHooks(t)
	base, err := os.MkdirTemp("/tmp", "ct")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(base) })
	dir := filepath.Join(base, "logs")
	createFile(t, filepath.Join(dir, "a.log"), 0644)
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "fifo"), 0644))
	l, err := net.Listen("unix", filepath.Join(dir, "sock"))
	require.NoError(t, err)
	defer l.Close()

	var seen []string
	chownIn = func(f *os.File, _ string, path string, uid, gid int) error {
		seen = append(seen, path)
		return f.Chown(uid, gid)
	}
	require.NoError(t, chownRecursive(os.Getuid(), os.Getgid(), dir))
	assert.Equal(t, []string{".", "a.log"}, seen)
}

func TestSkippableOpenErr(t *testing.T) {
	pe := func(e error) error { return &os.PathError{Op: "open", Path: "x", Err: e} }
	for _, e := range []error{os.ErrNotExist, syscall.ELOOP, syscall.EMLINK, syscall.ENXIO, syscall.EOPNOTSUPP, syscall.ENODEV} {
		assert.True(t, skippableOpenErr(pe(e)), "%v", e)
	}
	for _, e := range []error{syscall.EACCES, syscall.EIO} {
		assert.False(t, skippableOpenErr(pe(e)), "%v", e)
	}
}
