// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build windows

package translatedconfig

import (
	"errors"
	"os"
)

var ErrNotRegular = errors.New("not a regular file with a single link")

func WriteFile(path string, data []byte, perm os.FileMode) error {
	return os.WriteFile(path, data, perm)
}

func ReadFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func AddMode(string, os.FileMode) error {
	return nil
}
