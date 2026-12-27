// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package state

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

func TestFilePath(t *testing.T) {
	testDir := filepath.Join("tmp", "state")
	testCases := map[string]struct {
		dir  string
		name string
		want string
	}{
		"WithoutDirectory": {
			dir:  "",
			name: "test",
			want: "",
		},
		"WithFilePath": {
			dir:  testDir,
			name: "/var/log/file.log",
			want: filepath.Join(testDir, "_var_log_file.log_b35e2cb000d4be47de6e5492db29ff16"),
		},
		"WithSpaces": {
			dir:  testDir,
			name: "replace spaces with underscores",
			want: filepath.Join(testDir, "replace_spaces_with_underscores_f99b75b3efc2dc8e3de06312fa89b450"),
		},
		"WithColons": {
			dir:  testDir,
			name: "replace:colons:with:underscores",
			want: filepath.Join(testDir, "replace_colons_with_underscores_f1430fb90b68509f091633eaf3571e8e"),
		},
	}
	for name, testCase := range testCases {
		t.Run(name, func(t *testing.T) {
			got := FilePath(testCase.dir, testCase.name)
			assert.Equal(t, testCase.want, got)
		})
	}
}

func TestFilePathUnique(t *testing.T) {
	a := FilePath("state", "a_b")
	b := FilePath("state", "a/b")
	assert.Equal(t, filepath.Join("state", "a_b_648fa9b31bc7ff7eb914e7a7180f07e0"), a)
	assert.Equal(t, filepath.Join("state", "a_b_c14cddc033f64b9dea80ea675cf280a0"), b)
}

func TestClearSharedLegacyNames(t *testing.T) {
	cfgs := []ManagerConfig{
		{StateFileDir: "state", Name: "a_b", LegacyName: "a"},
		{StateFileDir: "state", Name: "a/b", LegacyName: "a"},
		{StateFileDir: "state", Name: "c", LegacyName: "c"},
	}
	ClearSharedLegacyNames(cfgs)
	assert.Equal(t, "", cfgs[0].LegacyName)
	assert.Equal(t, "", cfgs[1].LegacyName)
	assert.Equal(t, "c", cfgs[2].LegacyName)
}

func TestFilePathLongName(t *testing.T) {
	for name, path := range map[string]string{
		"ASCII":     "/var/log/" + strings.Repeat("a", 400) + ".log",
		"Multibyte": "/var/log/" + strings.Repeat("\u00e9", 200) + ".log",
	} {
		t.Run(name, func(t *testing.T) {
			got := filepath.Base(FilePath("state", path))
			assert.LessOrEqual(t, len(got), maxFileNameLen)
			assert.True(t, utf8.ValidString(got))
			sum := sha256.Sum256([]byte(path))
			assert.True(t, strings.HasSuffix(got, "_"+hex.EncodeToString(sum[:nameHashLen])), got)
			assert.NotEqual(t, got, filepath.Base(FilePath("state", path+"x")))
		})
	}
}

func TestManagerConfig(t *testing.T) {
	testDir := filepath.Join("tmp", "state")
	cfg := ManagerConfig{
		StateFileDir: testDir,
		Name:         "no_prefix.log",
	}
	assert.Equal(t, filepath.Join(testDir, "no_prefix.log_1000623b6fca967a0072794ca6233f04"), cfg.StateFilePath())
	assert.Equal(t, filepath.Join(testDir, "no_prefix.log"), cfg.legacyStateFilePath())
	cfg = ManagerConfig{
		StateFileDir:    testDir,
		StateFilePrefix: "dormant volca",
		Name:            "no_prefix.log",
	}
	assert.Equal(t, filepath.Join(testDir, "dormant_volcano_prefix.log_dff720642da117006f2ecfda4aeb2bbd"), cfg.StateFilePath())
	assert.Equal(t, filepath.Join(testDir, "dormant_volcano_prefix.log"), cfg.legacyStateFilePath())
	assert.Equal(t, "", ManagerConfig{Name: "no_dir.log"}.legacyStateFilePath())
}
