// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux

package fileopen

import (
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	maxLinks    = 40
	maxAttempts = 3
	rootUID     = 0
)

var (
	isPrivileged      = privileged
	canSwitchIdentity = canSwitch
	lookupOwner       = lookupIdentity
	openAsOwner       = openAsOwnerThread
	restoreIdentity   = restoreThread
	isTrustedOwner    = func(uid uint32) bool { return uid == rootUID }
	openat2           = unix.Openat2
	afterWalk         = func() {}
)

var errChanged = errors.New("file changed while it was opened")

type link struct {
	uid uint32
	dev uint64
}

type resolved struct {
	dir   int
	fd    int
	base  string
	stat  unix.Stat_t
	links []link
}

func (r *resolved) close() {
	_ = unix.Close(r.fd)
	_ = unix.Close(r.dir)
}

func open(name string, mode Mode) (*os.File, error) {
	if mode == Never {
		return openNever(name)
	}
	if !isPrivileged() {
		return os.Open(name)
	}
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		var f *os.File
		if f, err = openTrusted(name); !errors.Is(err, errChanged) {
			return f, err
		}
	}
	return nil, refused(name, ReasonChanged, -1, nil)
}

func check(name string, mode Mode) error {
	if mode == Trusted && !isPrivileged() {
		return nil
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		r, err := walk(name, mode == Never)
		if err != nil {
			return err
		}
		err = checkLinks(name, r)
		r.close()
		if !errors.Is(err, errChanged) {
			return err
		}
	}
	return refused(name, ReasonChanged, -1, nil)
}

func hardlinkSuspect(name string) bool {
	if !isPrivileged() {
		return false
	}
	var st unix.Stat_t
	if unix.Stat(name, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink < 2 || st.Uid != rootUID {
		return false
	}
	target, err := filepath.EvalSymlinks(name)
	if err != nil {
		return false
	}
	var dir unix.Stat_t
	if unix.Stat(filepath.Dir(target), &dir) != nil {
		return false
	}
	return dir.Uid != rootUID || dir.Mode&0o002 != 0 || (dir.Mode&0o020 != 0 && dir.Gid != rootUID)
}

func openTrusted(name string) (*os.File, error) {
	r, err := walk(name, false)
	if err != nil {
		return nil, err
	}
	defer r.close()
	if err = checkLinks(name, r); err != nil {
		return nil, err
	}
	afterWalk()
	return r.openRead(name)
}

func openNever(name string) (*os.File, error) {
	fd, err := openat2(unix.AT_FDCWD, name, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOCTTY,
		Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	switch {
	case err == nil:
		return newFile(fd, name)
	case errors.Is(err, unix.ELOOP):
		return nil, refused(name, ReasonNever, -1, nil)
	case errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EPERM):
		for attempt := 0; attempt < maxAttempts; attempt++ {
			var f *os.File
			if f, err = openWalked(name); !errors.Is(err, errChanged) {
				return f, err
			}
		}
		return nil, refused(name, ReasonChanged, -1, nil)
	}
	return nil, &os.PathError{Op: "open", Path: name, Err: err}
}

func openWalked(name string) (*os.File, error) {
	r, err := walk(name, true)
	if err != nil {
		return nil, err
	}
	defer r.close()
	afterWalk()
	return r.openRead(name)
}

func remove(name string, mode Mode) error {
	if mode == Trusted && !isPrivileged() {
		return os.Remove(name)
	}
	dir, base := filepath.Split(name)
	if base == "" || base == "." || base == ".." {
		return &os.PathError{Op: "remove", Path: name, Err: unix.EINVAL}
	}
	if dir == "" {
		dir = "."
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := removeFrom(name, dir, base, mode); !errors.Is(err, errChanged) {
			return err
		}
	}
	return refused(name, ReasonChanged, -1, nil)
}

func removeFrom(name, dir, base string, mode Mode) error {
	r, err := walk(dir, mode == Never)
	if err != nil {
		return err
	}
	defer r.close()
	if err = checkLinks(dir, r); err != nil {
		var re *RefusedError
		if errors.As(err, &re) {
			re.Path = name
			return re
		}
		return err
	}
	if r.stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		return &os.PathError{Op: "remove", Path: name, Err: unix.ENOTDIR}
	}
	if err = unix.Unlinkat(r.fd, base, 0); err != nil {
		return &os.PathError{Op: "remove", Path: name, Err: err}
	}
	return nil
}

func walk(name string, refuseLinks bool) (*resolved, error) {
	pathErr := func(err error) error {
		return &os.PathError{Op: "open", Path: name, Err: err}
	}
	if name == "" {
		return nil, pathErr(unix.ENOENT)
	}
	dir, err := openStart(name)
	if err != nil {
		return nil, pathErr(err)
	}
	var links []link
	followed := 0
	rest := components(name)
	if len(rest) == 0 {
		rest = []string{"."}
	}
	for len(rest) > 0 {
		c := rest[0]
		rest = rest[1:]
		fd, err := unix.Openat(dir, c, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			_ = unix.Close(dir)
			return nil, pathErr(err)
		}
		var st unix.Stat_t
		if err = unix.Fstat(fd, &st); err != nil {
			_ = unix.Close(fd)
			_ = unix.Close(dir)
			return nil, pathErr(err)
		}
		if st.Mode&unix.S_IFMT == unix.S_IFLNK {
			if refuseLinks {
				_ = unix.Close(fd)
				_ = unix.Close(dir)
				return nil, refused(name, ReasonNever, -1, nil)
			}
			target, err := readLink(fd)
			_ = unix.Close(fd)
			if err != nil {
				_ = unix.Close(dir)
				return nil, pathErr(err)
			}
			if followed++; followed > maxLinks {
				_ = unix.Close(dir)
				return nil, pathErr(unix.ELOOP)
			}
			if !isTrustedOwner(st.Uid) {
				links = append(links, link{uid: st.Uid, dev: st.Dev})
			}
			if strings.HasPrefix(target, "/") {
				_ = unix.Close(dir)
				if dir, err = unix.Open("/", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0); err != nil {
					return nil, pathErr(err)
				}
			}
			rest = append(components(target), rest...)
			if len(rest) == 0 {
				rest = []string{"."}
			}
			continue
		}
		if len(rest) == 0 {
			return &resolved{dir: dir, fd: fd, base: c, stat: st, links: links}, nil
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			_ = unix.Close(fd)
			_ = unix.Close(dir)
			return nil, pathErr(unix.ENOTDIR)
		}
		_ = unix.Close(dir)
		dir = fd
	}
	_ = unix.Close(dir)
	return nil, pathErr(unix.ENOENT)
}

func openStart(name string) (int, error) {
	start := "."
	if strings.HasPrefix(name, "/") {
		start = "/"
	}
	return unix.Open(start, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
}

func components(path string) []string {
	var parts []string
	for _, c := range strings.Split(path, "/") {
		if c != "" && c != "." {
			parts = append(parts, c)
		}
	}
	return parts
}

func readLink(fd int) (string, error) {
	for size := 256; ; size *= 2 {
		buf := make([]byte, size)
		n, err := unix.Readlinkat(fd, "", buf)
		if err != nil {
			return "", err
		}
		if n < size {
			if n == 0 {
				return "", unix.ENOENT
			}
			return string(buf[:n]), nil
		}
	}
}

func checkLinks(name string, r *resolved) error {
	if len(r.links) == 0 {
		return nil
	}
	for _, l := range r.links {
		if l.dev != r.stat.Dev {
			return refused(name, ReasonOtherFilesystem, int(l.uid), nil)
		}
	}
	if !canSwitchIdentity() {
		for _, l := range r.links {
			if err := linkOwnsTarget(name, l, r, nil); err != nil {
				return err
			}
		}
		return nil
	}
	checked := make(map[uint32]bool, len(r.links))
	for _, l := range r.links {
		if checked[l.uid] {
			continue
		}
		checked[l.uid] = true
		id, err := lookupOwner(l.uid)
		if noUserEntry(err) {
			// The agent cannot open the target as an owner that has no user database
			// entry, for example in a container image without /etc/passwd. Apply the
			// rule used when the agent cannot switch identity instead. Like that rule, it
			// does not check that the owner can reach the target, and for Remove the
			// target is the directory that holds the file.
			if err := linkOwnsTarget(name, l, r, err); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return refused(name, ReasonCheckFailed, int(l.uid), err)
		}
		dev, ino, err := openAsOwner(id, name)
		switch {
		case errors.Is(err, unix.EACCES), errors.Is(err, unix.EPERM):
			return refused(name, ReasonOwnerCannotRead, int(l.uid), nil)
		case err != nil:
			return refused(name, ReasonCheckFailed, int(l.uid), err)
		case dev != r.stat.Dev || ino != r.stat.Ino:
			return errChanged
		}
	}
	return nil
}

// linkOwnsTarget refuses name unless the owner of l also owns the resolved target.
func linkOwnsTarget(name string, l link, r *resolved, cause error) error {
	if l.uid != r.stat.Uid {
		return refused(name, ReasonOwnerMismatch, int(l.uid), cause)
	}
	return nil
}

// noUserEntry reports whether a lookup failed because the user database has no
// entry for the owner or is missing.
func noUserEntry(err error) bool {
	var unknown user.UnknownUserIdError
	return errors.As(err, &unknown) || errors.Is(err, fs.ErrNotExist)
}

func (r *resolved) openRead(name string) (*os.File, error) {
	fd, err := unix.Openat(r.dir, r.base, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if errors.Is(err, unix.ELOOP) {
		return nil, errChanged
	}
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	if st.Dev != r.stat.Dev || st.Ino != r.stat.Ino {
		_ = unix.Close(fd)
		return nil, errChanged
	}
	return newFile(fd, name)
}

func newFile(fd int, name string) (*os.File, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	if st.Mode&unix.S_IFMT == unix.S_IFIFO {
		if err := unix.SetNonblock(fd, true); err != nil {
			_ = unix.Close(fd)
			return nil, &os.PathError{Op: "open", Path: name, Err: err}
		}
	}
	return os.NewFile(uintptr(fd), name), nil
}
