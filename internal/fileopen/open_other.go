// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build !linux && !windows

package fileopen

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const maxLinks = 40

var (
	isPrivileged   = func() bool { return os.Geteuid() == 0 }
	isTrustedOwner = func(uid uint32) bool { return uid == 0 }
	deviceOf       = func(info os.FileInfo) (uint64, bool) {
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return 0, false
		}
		return uint64(st.Dev), true
	}
)

func open(name string, mode Mode) (*os.File, error) {
	if mode == Trusted && !isPrivileged() {
		return os.Open(name)
	}
	target, err := resolve(name, mode)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, target) {
		_ = f.Close()
		return nil, refused(name, ReasonChanged, -1, err)
	}
	return f, nil
}

func remove(name string, mode Mode) error {
	if mode == Trusted && !isPrivileged() {
		return os.Remove(name)
	}
	if _, err := resolve(filepath.Dir(name), mode); err != nil {
		return err
	}
	return os.Remove(name)
}

func hardlinkSuspect(string) bool {
	return false
}

func check(name string, mode Mode) error {
	if mode == Trusted && !isPrivileged() {
		return nil
	}
	_, err := resolve(name, mode)
	return err
}

func resolve(name string, mode Mode) (os.FileInfo, error) {
	type untrusted struct {
		uid uint32
		dev uint64
	}
	var links []untrusted
	resolvedPath := "/"
	if !filepath.IsAbs(name) {
		resolvedPath = "."
	}
	rest := strings.Split(filepath.ToSlash(name), "/")
	followed := 0
	var info os.FileInfo
	for len(rest) > 0 {
		c := rest[0]
		rest = rest[1:]
		if c == "" || c == "." {
			continue
		}
		next := filepath.Join(resolvedPath, c)
		var err error
		if info, err = os.Lstat(next); err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			resolvedPath = next
			continue
		}
		if mode == Never {
			return nil, refused(name, ReasonNever, -1, nil)
		}
		if followed++; followed > maxLinks {
			return nil, &os.PathError{Op: "open", Path: name, Err: syscall.ELOOP}
		}
		uid, ok := ownerOf(info)
		if !ok {
			return nil, refused(name, ReasonCheckFailed, -1, nil)
		}
		if !isTrustedOwner(uid) {
			dev, ok := deviceOf(info)
			if !ok {
				return nil, refused(name, ReasonCheckFailed, -1, nil)
			}
			links = append(links, untrusted{uid: uid, dev: dev})
		}
		target, err := os.Readlink(next)
		if err != nil {
			return nil, err
		}
		if filepath.IsAbs(target) {
			resolvedPath = "/"
		}
		rest = append(strings.Split(filepath.ToSlash(target), "/"), rest...)
	}
	target, err := os.Stat(resolvedPath)
	if err != nil {
		return nil, err
	}
	targetUID, ownerOK := ownerOf(target)
	targetDev, devOK := deviceOf(target)
	for _, l := range links {
		if !ownerOK || l.uid != targetUID {
			return nil, refused(name, ReasonOwnerMismatch, int(l.uid), nil)
		}
		if !devOK || l.dev != targetDev {
			return nil, refused(name, ReasonOtherFilesystem, int(l.uid), nil)
		}
	}
	return target, nil
}

func ownerOf(info os.FileInfo) (uint32, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}
