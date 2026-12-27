// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package collect_list

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-cloudwatch-agent/translator/context"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/agent"
)

func TestFileConfigOutputReplacesNonRegularFile(t *testing.T) {
	base := t.TempDir()
	etc := filepath.Join(base, "etc")
	require.NoError(t, os.Mkdir(etc, 0o755))
	target := filepath.Join(base, "target")
	require.NoError(t, os.WriteFile(target, []byte("root-owned content\n"), 0o600))
	path := filepath.Join(etc, logConfigOutputFileName)
	require.NoError(t, os.Symlink(target, path))

	context.CurrentContext().SetOutputTomlFilePath(filepath.Join(etc, "amazon-cloudwatch-agent.toml"))
	agent.Global_Config.Region = "us-east-1"
	t.Cleanup(func() {
		context.ResetContext()
		agent.Global_Config.Region = ""
	})

	var input interface{}
	require.NoError(t, json.Unmarshal([]byte(`{"collect_list":[{"file_path":"path1","log_group_name":"group1"}]}`), &input))
	new(FileConfig).ApplyRule(input)

	b, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "root-owned content\n", string(b))

	fi, err := os.Lstat(path)
	require.NoError(t, err)
	assert.True(t, fi.Mode().IsRegular())
	b, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, `{"version":"1","log_configs":[{"log_group_name":"group1"}],"region":"us-east-1"}`, string(b))
}
