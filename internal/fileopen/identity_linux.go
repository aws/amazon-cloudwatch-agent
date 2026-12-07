// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux

package fileopen

import (
	"errors"
	"fmt"
	"math"
	"os/user"
	"runtime"
	"slices"
	"strconv"
	"unsafe"

	"golang.org/x/sys/unix"
)

type identity struct {
	uid    int
	gid    int
	groups []uint32
}

func effectiveCaps() (uint64, error) {
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capget(&hdr, &data[0]); err != nil {
		return 0, err
	}
	return uint64(data[0].Effective) | uint64(data[1].Effective)<<32, nil
}

func hasCaps(caps uint64, want ...int) bool {
	for _, c := range want {
		if caps&(1<<uint(c)) == 0 {
			return false
		}
	}
	return true
}

func privileged() bool {
	if unix.Geteuid() == rootUID {
		return true
	}
	caps, err := effectiveCaps()
	if err != nil {
		return true
	}
	return hasCaps(caps, unix.CAP_DAC_OVERRIDE) || hasCaps(caps, unix.CAP_DAC_READ_SEARCH)
}

func canSwitch() bool {
	caps, err := effectiveCaps()
	return err == nil && hasCaps(caps, unix.CAP_SETUID, unix.CAP_SETGID)
}

func lookupIdentity(uid uint32) (identity, error) {
	u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err != nil {
		return identity{}, err
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return identity{}, fmt.Errorf("primary group of uid %d: %w", uid, err)
	}
	ids, err := u.GroupIds()
	if err != nil {
		return identity{}, fmt.Errorf("groups of uid %d: %w", uid, err)
	}
	groups := make([]uint32, 0, len(ids))
	for _, id := range ids {
		g, err := strconv.ParseUint(id, 10, 32)
		if err != nil {
			return identity{}, fmt.Errorf("group %q of uid %d: %w", id, uid, err)
		}
		groups = append(groups, uint32(g))
	}
	return identity{uid: int(uid), gid: gid, groups: groups}, nil
}

func openAsOwnerThread(id identity, name string) (uint64, uint64, error) {
	type result struct {
		dev, ino uint64
		err      error
	}
	ch := make(chan result, 1)
	go func() {
		runtime.LockOSThread()
		saved, err := currentThread()
		if err != nil {
			runtime.UnlockOSThread()
			ch <- result{err: err}
			return
		}
		var r result
		if r.err = becomeOwner(id); r.err == nil {
			r.dev, r.ino, r.err = statOpen(name)
		}
		if restoreIdentity(saved) == nil {
			runtime.UnlockOSThread()
		}
		ch <- r
	}()
	r := <-ch
	return r.dev, r.ino, r.err
}

func statOpen(name string) (uint64, uint64, error) {
	fd, err := unix.Open(name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, 0, err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		return 0, 0, err
	}
	return st.Dev, st.Ino, nil
}

var errIdentity = errors.New("could not switch to the link owner identity")

type threadState struct {
	fsuid, fsgid int
	groups       []uint32
	caps         [2]unix.CapUserData
}

func currentThread() (threadState, error) {
	var t threadState
	t.fsuid, _ = unix.SetfsuidRetUid(-1)
	t.fsgid, _ = unix.SetfsgidRetGid(-1)
	groups, err := unix.Getgroups()
	if err != nil {
		return t, fmt.Errorf("%w: getgroups: %w", errIdentity, err)
	}
	for _, g := range groups {
		if g < 0 || g > math.MaxUint32 {
			return t, fmt.Errorf("%w: getgroups: group %d out of range", errIdentity, g)
		}
		t.groups = append(t.groups, uint32(g))
	}
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	if err = unix.Capget(&hdr, &t.caps[0]); err != nil {
		return t, fmt.Errorf("%w: capget: %w", errIdentity, err)
	}
	return t, nil
}

func becomeOwner(id identity) error {
	if err := setThreadGroups(id.groups); err != nil {
		return err
	}
	_, _ = unix.SetfsgidRetGid(id.gid)
	_, _ = unix.SetfsuidRetUid(id.uid)
	t, err := currentThread()
	if err != nil {
		return err
	}
	if t.fsuid != id.uid || t.fsgid != id.gid {
		return fmt.Errorf("%w: fsuid %d fsgid %d", errIdentity, id.uid, id.gid)
	}
	t.caps[0].Effective, t.caps[1].Effective = 0, 0
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	if err = unix.Capset(&hdr, &t.caps[0]); err != nil {
		return fmt.Errorf("%w: capset: %w", errIdentity, err)
	}
	return nil
}

func restoreThread(saved threadState) error {
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	caps := saved.caps
	if err := unix.Capset(&hdr, &caps[0]); err != nil {
		return err
	}
	_, _ = unix.SetfsuidRetUid(saved.fsuid)
	_, _ = unix.SetfsgidRetGid(saved.fsgid)
	if err := setThreadGroups(saved.groups); err != nil {
		return err
	}
	got, err := currentThread()
	if err != nil {
		return err
	}
	if got.fsuid != saved.fsuid || got.fsgid != saved.fsgid || !slices.Equal(got.groups, saved.groups) ||
		got.caps[0].Effective != saved.caps[0].Effective || got.caps[1].Effective != saved.caps[1].Effective {
		return errIdentity
	}
	return nil
}

func setThreadGroups(groups []uint32) error {
	var p unsafe.Pointer
	if len(groups) > 0 {
		p = unsafe.Pointer(&groups[0])
	}
	if _, _, errno := unix.RawSyscall(unix.SYS_SETGROUPS, uintptr(len(groups)), uintptr(p), 0); errno != 0 {
		return fmt.Errorf("%w: setgroups: %w", errIdentity, errno)
	}
	return nil
}
