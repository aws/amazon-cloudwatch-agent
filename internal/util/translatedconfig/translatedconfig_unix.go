// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package translatedconfig

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"

	"github.com/aws/amazon-cloudwatch-agent/internal/util/fileinfo"
)

var ErrNotRegular = errors.New("not a regular file with a single link")

const maxAttempts = 3

var beforeCreate = func(string) {}

func WriteFile(path string, data []byte, perm os.FileMode) error {
	for attempt := 0; attempt < maxAttempts; attempt++ {
		f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		switch {
		case err == nil:
			afterOpen(path)
			fi, statErr := f.Stat()
			if statErr == nil && fileinfo.IsSingleRegularFile(fi) && stillNamed(path, fi) {
				return writeAndClose(f, data, true)
			}
			f.Close()
			if err := remove(path); err != nil {
				return err
			}
		case errors.Is(err, os.ErrNotExist):
		default:
			fi, statErr := os.Lstat(path)
			switch {
			case statErr != nil, fi.Mode().IsRegular(), fi.IsDir():
				return err
			}
			if err := remove(path); err != nil {
				return fmt.Errorf("unable to replace %s: %w", path, err)
			}
		}

		beforeCreate(path)
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
		if err == nil {
			return writeAndClose(f, data, false)
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return fmt.Errorf("unable to write %s: it keeps being replaced", path)
}

var afterOpen = func(string) {}

func stillNamed(path string, fi os.FileInfo) bool {
	named, err := os.Lstat(path)
	return err == nil && fileinfo.IsSameSingleRegularFile(fi, named)
}

func notRegularAt(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && !fi.Mode().IsRegular() && !fi.IsDir()
}

func remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func writeAndClose(f *os.File, data []byte, truncate bool) error {
	if truncate {
		if err := f.Truncate(0); err != nil {
			f.Close()
			return err
		}
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func ReadFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) || notRegularAt(path) {
			return nil, fmt.Errorf("%s: %w", path, ErrNotRegular)
		}
		return nil, err
	}
	defer f.Close()
	afterOpen(path)
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, &os.PathError{Op: "read", Path: path, Err: syscall.EISDIR}
	}
	if !fileinfo.IsSingleRegularFile(fi) || !stillNamed(path, fi) {
		return nil, fmt.Errorf("%s: %w", path, ErrNotRegular)
	}
	return io.ReadAll(f)
}

func AddMode(path string, add os.FileMode) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) || notRegularAt(path) {
			return nil
		}
		return err
	}
	defer f.Close()
	afterOpen(path)
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fileinfo.IsSingleRegularFile(fi) || !stillNamed(path, fi) {
		return nil
	}
	keep := fi.Mode() & (os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
	return f.Chmod(keep | add)
}
