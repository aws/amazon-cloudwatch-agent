// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux

package fileopen

import (
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type rootFixture struct {
	dir                  string
	nobody, daemon       int
	nobodyGid, daemonGid int
}

func newRootFixture(t *testing.T) *rootFixture {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	f := &rootFixture{}
	f.nobody, f.nobodyGid = lookupTestUser(t, "nobody")
	f.daemon, f.daemonGid = lookupTestUser(t, "daemon")
	dir, err := os.MkdirTemp("", "fileopen-root")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	dir, err = filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(dir, 0o755))
	f.dir = dir
	return f
}

func lookupTestUser(t *testing.T, name string) (int, int) {
	t.Helper()
	u, err := user.Lookup(name)
	if err != nil {
		t.Skipf("needs user %s: %v", name, err)
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	return uid, gid
}

func (f *rootFixture) file(t *testing.T, name string, mode os.FileMode, uid, gid int) string {
	t.Helper()
	path := filepath.Join(f.dir, name)
	writeFile(t, path, name+"\n", mode)
	require.NoError(t, os.Chown(path, uid, gid))
	return path
}

func (f *rootFixture) link(t *testing.T, name, target string, uid int) string {
	t.Helper()
	path := filepath.Join(f.dir, name)
	require.NoError(t, os.Symlink(target, path))
	require.NoError(t, os.Lchown(path, uid, uid))
	return path
}

func TestRootOutcomes(t *testing.T) {
	f := newRootFixture(t)
	secret := f.file(t, "secret", 0o600, 0, 0)
	public := f.file(t, "public", 0o644, 0, 0)
	group := f.file(t, "group", 0o640, 0, f.daemonGid)
	nobodyOnly := f.file(t, "nobody-only", 0o600, f.nobody, f.nobodyGid)
	unknownOwned := f.file(t, "unknown-owned", 0o600, 54321, 54321)

	for name, tc := range map[string]struct {
		path   string
		want   string
		reason Reason
		owner  int
	}{
		"RootLinkToRootOnlyFile":            {path: f.link(t, "root-secret.log", secret, 0), want: "secret\n"},
		"UserLinkToRootOnlyFile":            {path: f.link(t, "nobody-secret.log", secret, f.nobody), reason: ReasonOwnerCannotRead, owner: f.nobody},
		"UserLinkToReadableFile":            {path: f.link(t, "nobody-public.log", public, f.nobody), want: "public\n"},
		"UserLinkToOtherFilesystem":         {path: f.link(t, "nobody-status.log", "/proc/self/status", f.nobody), reason: ReasonOtherFilesystem, owner: f.nobody},
		"GroupMemberLink":                   {path: f.link(t, "daemon-group.log", group, f.daemon), want: "group\n"},
		"NonMemberLinkToGroupFile":          {path: f.link(t, "nobody-group.log", group, f.nobody), reason: ReasonOwnerCannotRead, owner: f.nobody},
		"OwnerWithoutPasswdEntry":           {path: f.link(t, "unknown-public.log", public, 54321), reason: ReasonOwnerMismatch, owner: 54321},
		"OwnerWithoutPasswdEntryOwnsTarget": {path: f.link(t, "unknown-owned.log", unknownOwned, 54321), want: "unknown-owned\n"},
		"OwnerWithoutPasswdEntryDirectory":  {path: filepath.Join(f.link(t, "unknown-dir", f.dir, 54321), "unknown-owned"), want: "unknown-owned\n"},
		"ChainEveryOwnerCanRead":            {path: f.link(t, "chain-ok.log", f.link(t, "chain-ok-inner", nobodyOnly, f.nobody), f.nobody), want: "nobody-only\n"},
		"ChainOneOwnerCannotRead":           {path: f.link(t, "chain-bad.log", f.link(t, "chain-bad-inner", nobodyOnly, f.daemon), f.nobody), reason: ReasonOwnerCannotRead, owner: f.daemon},
		"RootLinkToUserLinkToSecret":        {path: f.link(t, "root-nobody.log", f.link(t, "root-nobody-inner", secret, f.nobody), 0), reason: ReasonOwnerCannotRead, owner: f.nobody},
		"UserDirectoryLinkToRootDir":        {path: filepath.Join(f.link(t, "nobody-etc", f.dir, f.nobody), "secret"), reason: ReasonOwnerCannotRead, owner: f.nobody},
		"UserDirectoryLinkReadable":         {path: filepath.Join(f.link(t, "nobody-dir", f.dir, f.nobody), "public"), want: "public\n"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Open(tc.path, Trusted)
			if tc.reason != "" {
				assertRefused(t, err, tc.reason)
				assert.Equal(t, tc.owner, err.(*RefusedError).Owner)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, readAll(t, got))
		})
	}
}

func statusFields(t *testing.T, path string, names ...string) map[string]string {
	t.Helper()
	status, err := os.ReadFile(path)
	require.NoError(t, err)
	fields := map[string]string{}
	for _, line := range strings.Split(string(status), "\n") {
		for _, name := range names {
			if strings.HasPrefix(line, name+":") {
				fields[name] = strings.Join(strings.Fields(line[len(name)+1:]), " ")
			}
		}
	}
	return fields
}

func TestRootIdentityDoesNotLeak(t *testing.T) {
	f := newRootFixture(t)
	want := statusFields(t, "/proc/self/status", "CapEff", "Groups")
	require.Len(t, want, 2)
	secret := f.file(t, "secret", 0o600, 0, 0)
	public := f.file(t, "public", 0o644, 0, 0)
	allowed := f.link(t, "allowed.log", public, f.nobody)
	denied := f.link(t, "denied.log", secret, f.nobody)

	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := allowed
			if i%2 == 1 {
				name = denied
			}
			if file, err := Open(name, Trusted); err == nil {
				_ = file.Close()
			}
		}(i)
	}
	wg.Wait()

	for i := 0; i < 64; i++ {
		file, err := os.Open(secret)
		require.NoError(t, err)
		_ = file.Close()
	}
	tasks, err := filepath.Glob("/proc/self/task/*/status")
	require.NoError(t, err)
	for _, task := range tasks {
		status, err := os.ReadFile(task)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(status), "\n") {
			if strings.HasPrefix(line, "Uid:") || strings.HasPrefix(line, "Gid:") {
				assert.Equal(t, []string{line[:4], "0", "0", "0", "0"}, strings.Fields(line), task)
			}
		}
		if got := statusFields(t, task, "CapEff", "Groups"); len(got) == 2 {
			assert.Equal(t, want, got, task)
		}
	}
}

func TestRootThreadRoundTrip(t *testing.T) {
	f := newRootFixture(t)
	id, err := lookupIdentity(testID(t, f.nobody))
	require.NoError(t, err)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		saved, err := currentThread()
		if !assert.NoError(t, err) || !assert.NoError(t, becomeOwner(id)) {
			return
		}
		owner, err := currentThread()
		if assert.NoError(t, err) {
			assert.Equal(t, id.uid, owner.fsuid)
			assert.Equal(t, id.gid, owner.fsgid)
			assert.Equal(t, id.groups, owner.groups)
			assert.Zero(t, owner.caps[0].Effective)
			assert.Zero(t, owner.caps[1].Effective)
		}
		if !assert.NoError(t, restoreThread(saved)) {
			return
		}
		restored, err := currentThread()
		if assert.NoError(t, err) && assert.Equal(t, saved, restored) {
			runtime.UnlockOSThread()
		}
	}()
	<-done
}

func TestRootHardlinkSuspect(t *testing.T) {
	f := newRootFixture(t)
	rootDir := filepath.Join(f.dir, "root-only")
	require.NoError(t, os.Mkdir(rootDir, 0o755))
	userDir := filepath.Join(f.dir, "user-writable")
	require.NoError(t, os.Mkdir(userDir, 0o755))
	require.NoError(t, os.Chown(userDir, f.nobody, f.nobodyGid))

	single := filepath.Join(rootDir, "single.log")
	writeFile(t, single, "x\n", 0o600)
	assert.False(t, HardlinkSuspect(single))

	linked := filepath.Join(rootDir, "linked.log")
	writeFile(t, linked, "x\n", 0o600)
	require.NoError(t, os.Link(linked, filepath.Join(userDir, "linked.log")))
	assert.False(t, HardlinkSuspect(linked))
	assert.True(t, HardlinkSuspect(filepath.Join(userDir, "linked.log")))

	require.NoError(t, os.Chmod(rootDir, 0o777))
	assert.True(t, HardlinkSuspect(linked))
}

func TestRootRemove(t *testing.T) {
	f := newRootFixture(t)
	private := filepath.Join(f.dir, "private")
	require.NoError(t, os.Mkdir(private, 0o700))
	target := filepath.Join(private, "app.log")
	writeFile(t, target, "x\n", 0o644)
	link := f.link(t, "nobody-private", private, f.nobody)
	assertRefused(t, Remove(filepath.Join(link, "app.log"), Trusted), ReasonOwnerCannotRead)
	assert.FileExists(t, target)
	rootLink := f.link(t, "root-private", private, 0)
	require.NoError(t, Remove(filepath.Join(rootLink, "app.log"), Trusted))
	assert.NoFileExists(t, target)
}

func TestRootRemoveOwnerWithoutPasswdEntry(t *testing.T) {
	f := newRootFixture(t)
	const unknown = 54321
	owned := filepath.Join(f.dir, "unknown-owned")
	require.NoError(t, os.Mkdir(owned, 0o755))
	require.NoError(t, os.Chown(owned, unknown, unknown))
	ownedFile := filepath.Join(owned, "app.log")
	writeFile(t, ownedFile, "x\n", 0o644)
	require.NoError(t, os.Chown(ownedFile, unknown, unknown))
	link := f.link(t, "unknown-owned-link", owned, unknown)
	require.NoError(t, Remove(filepath.Join(link, "app.log"), Trusted))
	assert.NoFileExists(t, ownedFile)

	rootDir := filepath.Join(f.dir, "root-dir")
	require.NoError(t, os.Mkdir(rootDir, 0o755))
	rootDirFile := filepath.Join(rootDir, "app.log")
	writeFile(t, rootDirFile, "x\n", 0o644)
	require.NoError(t, os.Chown(rootDirFile, unknown, unknown))
	rootDirLink := f.link(t, "unknown-root-dir-link", rootDir, unknown)
	err := Remove(filepath.Join(rootDirLink, "app.log"), Trusted)
	assertRefused(t, err, ReasonOwnerMismatch)
	assert.Equal(t, unknown, err.(*RefusedError).Owner)
	assert.FileExists(t, rootDirFile)
}
