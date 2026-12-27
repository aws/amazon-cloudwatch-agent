// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package fileinfo

import (
	"os"
	"syscall"
)

func IsSingleRegularFile(fi os.FileInfo) bool {
	if !fi.Mode().IsRegular() {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Nlink == 1
}

func IsSameSingleRegularFile(open, named os.FileInfo) bool {
	return IsSingleRegularFile(open) && IsSingleRegularFile(named) && os.SameFile(open, named)
}
