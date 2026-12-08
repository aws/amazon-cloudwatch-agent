// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build windows
// +build windows

package tail

import (
	"os"

	"github.com/aws/amazon-cloudwatch-agent/internal/fileopen"
	"github.com/aws/amazon-cloudwatch-agent/plugins/inputs/logfile/tail/winfile"
)

func OpenFile(name string, mode fileopen.Mode) (*os.File, error) {
	if mode == fileopen.Never {
		return fileopen.Open(name, mode)
	}
	return winfile.OpenFile(name, os.O_RDONLY, 0)
}
