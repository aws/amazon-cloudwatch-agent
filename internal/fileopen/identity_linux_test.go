// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux

package fileopen

import (
	"fmt"
	"math"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func init() {
	runtime.LockOSThread()
}

func TestCurrentThreadMatchesProcess(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	got, err := currentThread()
	require.NoError(t, err)
	assert.Equal(t, os.Geteuid(), got.fsuid)
	assert.Equal(t, os.Getegid(), got.fsgid)
	groups, err := unix.Getgroups()
	require.NoError(t, err)
	want := make([]uint32, 0, len(groups))
	for _, g := range groups {
		want = append(want, testID(t, g))
	}
	assert.Equal(t, want, append([]uint32{}, got.groups...))
	caps, err := effectiveCaps()
	require.NoError(t, err)
	assert.Equal(t, caps, uint64(got.caps[0].Effective)|uint64(got.caps[1].Effective)<<32)
}

func TestLookupIdentity(t *testing.T) {
	u, err := user.Current()
	require.NoError(t, err)
	id, err := lookupIdentity(testID(t, os.Getuid()))
	require.NoError(t, err)
	assert.Equal(t, os.Getuid(), id.uid)
	assert.Equal(t, u.Gid, strconv.Itoa(id.gid))
	ids, err := u.GroupIds()
	require.NoError(t, err)
	var want []uint32
	for _, s := range ids {
		g, err := strconv.ParseUint(s, 10, 32)
		require.NoError(t, err)
		want = append(want, uint32(g))
	}
	assert.Equal(t, want, append([]uint32(nil), id.groups...))

	unknown := uint32(54321)
	for ; unknown < 64000; unknown++ {
		if _, err := user.LookupId(strconv.FormatUint(uint64(unknown), 10)); err != nil {
			break
		}
	}
	_, err = lookupIdentity(unknown)
	assert.Error(t, err)
}

func TestSwitchNeedsPrivilege(t *testing.T) {
	if canSwitch() {
		t.Skip("needs a process without CAP_SETUID and CAP_SETGID")
	}
	if os.Geteuid() != rootUID {
		caps, err := effectiveCaps()
		require.NoError(t, err)
		assert.Equal(t, hasCaps(caps, unix.CAP_DAC_OVERRIDE) || hasCaps(caps, unix.CAP_DAC_READ_SEARCH), privileged())
	}
	id, err := lookupIdentity(testID(t, os.Getuid()))
	require.NoError(t, err)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		saved, err := currentThread()
		if !assert.NoError(t, err) {
			return
		}
		assert.ErrorIs(t, becomeOwner(id), errIdentity)
		got, err := currentThread()
		if assert.NoError(t, err) && assert.Equal(t, saved, got) {
			runtime.UnlockOSThread()
		}
	}()
	<-done
}

func TestOwnerThreadDiscardedWhenRestoreFails(t *testing.T) {
	saved := restoreIdentity
	t.Cleanup(func() { restoreIdentity = saved })
	tids := make(chan int, 1)
	restoreIdentity = func(threadState) error {
		tids <- unix.Gettid()
		return errIdentity
	}
	id, err := lookupIdentity(testID(t, os.Getuid()))
	require.NoError(t, err)
	_, _, _ = openAsOwnerThread(id, filepath.Join(t.TempDir(), "missing.log"))
	tid := <-tids
	require.NotEqual(t, os.Getpid(), tid, "the owner thread is the main thread")
	task := fmt.Sprintf("/proc/self/task/%d", tid)
	assert.Eventually(t, func() bool {
		_, err := os.Stat(task)
		return os.IsNotExist(err)
	}, 5*time.Second, 10*time.Millisecond, "thread %d went back to the runtime after a failed restore", tid)
}

func TestHasCaps(t *testing.T) {
	caps := uint64(1)<<unix.CAP_SETUID | uint64(1)<<unix.CAP_SETGID
	assert.True(t, hasCaps(caps, unix.CAP_SETUID, unix.CAP_SETGID))
	assert.False(t, hasCaps(caps, unix.CAP_SETUID, unix.CAP_DAC_OVERRIDE))
	assert.False(t, hasCaps(0, unix.CAP_DAC_READ_SEARCH))
	assert.True(t, hasCaps(caps), "no capability asked for")
}

func testID(t *testing.T, id int) uint32 {
	t.Helper()
	if id < 0 || id > math.MaxUint32 {
		t.Fatalf("id %d out of range", id)
		return 0
	}
	return uint32(id)
}
