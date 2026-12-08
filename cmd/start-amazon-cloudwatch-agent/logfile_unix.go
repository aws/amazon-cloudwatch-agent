// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"

	"github.com/aws/amazon-cloudwatch-agent/internal/util/fileinfo"
	"github.com/aws/amazon-cloudwatch-agent/tool/paths"
)

const openAppendAttempts = 3

var errNotRegular = errors.New("not a regular file with a single link")

func openLauncherLog() io.WriteCloser {
	f, err := openAppend(paths.AgentLogFilePath, 0644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "W! Not writing launcher messages to %s: %v \n", paths.AgentLogFilePath, err)
		return stderrCloser{}
	}
	return f
}

func openAppend(path string, perm os.FileMode) (*os.File, error) {
	for attempt := 0; attempt < openAppendAttempts; attempt++ {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		switch {
		case err == nil:
			afterLogOpen(path)
			fi, statErr := f.Stat()
			if statErr == nil && fileinfo.IsSingleRegularFile(fi) && logStillNamed(path, fi) {
				return f, nil
			}
			f.Close()
			return nil, fmt.Errorf("%s: %w", path, errNotRegular)
		case errors.Is(err, os.ErrNotExist):
			f, err = os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
			if err == nil {
				return f, nil
			}
			if !errors.Is(err, os.ErrExist) {
				return nil, err
			}
		case errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.ENXIO), errors.Is(err, syscall.EMLINK):
			return nil, fmt.Errorf("%s: %w", path, errNotRegular)
		default:
			return nil, err
		}
	}
	return nil, fmt.Errorf("unable to open %s: %w", path, errNotRegular)
}

var afterLogOpen = func(string) {}

func logStillNamed(path string, fi os.FileInfo) bool {
	named, err := os.Lstat(path)
	return err == nil && fileinfo.IsSameSingleRegularFile(fi, named)
}

type stderrCloser struct{}

func (stderrCloser) Write(p []byte) (int, error) { return os.Stderr.Write(p) }
func (stderrCloser) Close() error                { return nil }
