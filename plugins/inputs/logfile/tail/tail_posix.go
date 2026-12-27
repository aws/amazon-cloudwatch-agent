// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin || freebsd || netbsd || openbsd
// +build linux darwin freebsd netbsd openbsd

package tail

import (
	"os"

	"github.com/aws/amazon-cloudwatch-agent/internal/fileopen"
)

func OpenFile(name string, mode fileopen.Mode) (*os.File, error) {
	return fileopen.Open(name, mode)
}
