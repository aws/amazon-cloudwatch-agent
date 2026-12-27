// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin
// +build linux darwin

package user

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"syscall"

	"github.com/aws/amazon-cloudwatch-agent/internal/util/fileinfo"
)

var (
	agentLogDir = "/opt/aws/amazon-cloudwatch-agent/logs"
	agentVarDir = "/opt/aws/amazon-cloudwatch-agent/var"
	agentEtcDir = "/opt/aws/amazon-cloudwatch-agent/etc"
)

type ChownFunc func(name string, uid, gid int) error

var chown ChownFunc = os.Lchown

// DetectRunAsUser get the user name from toml config. It runs on all platforms except windows.
func DetectRunAsUser(configMap map[string]any) (string, error) {
	fmt.Printf("I! Detecting run_as_user...\n")
	if agentSection, ok := configMap["agent"]; ok {
		agent := agentSection.(map[string]any)
		if user, ok := agent["run_as_user"]; ok {
			if runAsUser, ok := user.(string); ok {
				return runAsUser, nil
			}
			log.Panicf("E! run_as_user is not string %v", user)
		}
		// agent section exists, but "run_as_user" does not exist, then use "root"
		return "root", nil
	}

	// no agent section, it means no run_as_user, use "root"
	return "root", nil
}

// changeFileOwner changes both user and group of a directory.
func changeFileOwner(uid, gid int) error {
	dirs := []string{agentLogDir, agentEtcDir, agentVarDir}
	log.Printf("I! Changing ownership of %v to %v:%v", dirs, uid, gid)
	for _, d := range dirs {
		if err := chownRecursive(uid, gid, d); err != nil {
			return err
		}
	}
	return nil
}

// chownRecursive would recursively change the ownership of the directory
// similar to `chown -R <dir>`, except it will igore any files that are:
//   - Executable
//   - With SUID or SGID bit set
//   - Allow anyone to write to
//   - Symbolic links
//
// This would prevent any accidental ownership change to files that are executable
// or with special purpose to be changed to be owned by root when run_as_user option
// is removed from the configuration
func chownRecursive(uid, gid int, dir string) error {
	if err := chownTree(uid, gid, dir); err != nil {
		return fmt.Errorf("error change owner of dir %s to %v:%v due to error: %w", dir, uid, gid, err)
	}
	return nil
}

func skipChown(fmode os.FileMode) bool {
	if fmode.IsRegular() {
		// Do not change ownership of files with SUID or SGID
		if fmode&os.ModeSetuid != 0 || fmode&os.ModeSetgid != 0 {
			return true
		}

		// Do not change ownership of executable files
		// Perm() returns the lower 7 bit of permission of file, which represes rwxrwxrws
		// 0111 maps to --x--x--x, so it would check any user have the execution right
		if fmode.Perm()&0111 != 0 {
			return true
		}

		// No need to change ownership of files that allow anyone to write to
		if fmode.Perm()&0002 != 0 {
			return true
		}
	}
	return fmode&os.ModeSymlink != 0
}

func skipChownInfo(fi os.FileInfo) bool {
	if skipChown(fi.Mode()) {
		return true
	}
	return !fi.Mode().IsDir() && !fileinfo.IsSingleRegularFile(fi)
}

var beforeChown = func(string) {}

func chownTree(uid, gid int, dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if skipChownInfo(fi) {
		return nil
	}
	if !fi.IsDir() {
		return chown(dir, uid, gid)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()

	return fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if swappedOrGone(root, path, err) {
				return nil
			}
			return err
		}
		info, err := d.Info()
		if err != nil {
			if swappedOrGone(root, path, err) {
				return nil
			}
			return err
		}
		if skipChownInfo(info) {
			return nil
		}
		beforeChown(filepath.Join(dir, path))
		return chownEntry(root, dir, path, uid, gid)
	})
}

func chownEntry(root *os.Root, dir, path string, uid, gid int) error {
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if skippableOpenErr(err) || swappedOrGone(root, path, err) {
			return nil
		}
		return err
	}
	defer f.Close()
	afterOpen(filepath.Join(dir, path))
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if skipChownInfo(fi) {
		return nil
	}
	if !fi.IsDir() {
		named, err := root.Lstat(path)
		if err != nil || !fileinfo.IsSameSingleRegularFile(fi, named) {
			return nil
		}
	}
	return chownIn(f, dir, path, uid, gid)
}

var afterOpen = func(string) {}

func swappedOrGone(root *os.Root, path string, err error) bool {
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	for p := path; p != "." && p != string(filepath.Separator); p = filepath.Dir(p) {
		fi, lerr := root.Lstat(p)
		if lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			return true
		}
		if errors.Is(lerr, fs.ErrNotExist) {
			return true
		}
	}
	return false
}

func skippableOpenErr(err error) bool {
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	switch errno {
	case syscall.ELOOP, syscall.EMLINK, syscall.ENXIO, syscall.EOPNOTSUPP, syscall.ENODEV:
		return true
	}
	return false
}

var chownIn = func(f *os.File, _ string, _ string, uid, gid int) error {
	return f.Chown(uid, gid)
}
