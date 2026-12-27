// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package runasuser

import (
	"errors"
	"os"
	osuser "os/user"
	"strconv"
	"syscall"
)

const oNoFollow = syscall.O_NOFOLLOW

const oReadFlags = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK

func fileUID(fi os.FileInfo) (int, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}

func isSymlinkErr(err error) bool {
	return errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK)
}

func ownerName(fi os.FileInfo) string {
	uid, ok := fileUID(fi)
	if !ok || uid == rootUID {
		return ""
	}
	return lookupUIDName(uid)
}

var lookupUIDName = func(uid int) string {
	u, err := osuser.LookupId(strconv.Itoa(uid))
	if err != nil || u.Username == "" || u.Username == rootUser {
		return ""
	}
	return u.Username
}

var lookupOwner = func(path string) string {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return ownerName(fi)
}

var lookupDirOwner = func(dir string) string {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return ""
	}
	return ownerName(fi)
}

func chownRoot(path string) error {
	return os.Lchown(path, rootUID, -1)
}
