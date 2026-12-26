// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package linux

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-cloudwatch-agent/tool/runtime"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/metrics/metrics_collect/disk"
)

func TestDisk_ToMap(t *testing.T) {
	expectedKey := "disk"
	expectedValue := map[string]interface{}{
		"resources":                []string{"*"},
		"ignore_file_system_types": []string{"tmpfs", "devtmpfs", "efivarfs", "tracefs", "squashfs", "overlay"},
		"measurement":              []string{"used_percent", "inodes_free"},
	}
	ctx := &runtime.Context{}
	conf := new(Disk)
	conf.Enable()
	key, value := conf.ToMap(ctx)
	assert.Equal(t, expectedKey, key)
	assert.Equal(t, expectedValue, value)
}

func TestDisk_ToMap_NamedMountsAreNotFiltered(t *testing.T) {
	conf := &Disk{Instances: []string{"/", "/dev/shm"}, UsedPercent: true}
	_, value := conf.ToMap(&runtime.Context{})
	assert.Equal(t, map[string]interface{}{
		"resources":   []string{"/", "/dev/shm"},
		"measurement": []string{"used_percent"},
	}, value)
}

func TestDisk_ToMap_TranslatesToIgnoreFs(t *testing.T) {
	conf := new(Disk)
	conf.Enable()
	key, value := conf.ToMap(&runtime.Context{})
	content, err := json.Marshal(map[string]interface{}{key: value})
	require.NoError(t, err)
	var input interface{}
	require.NoError(t, json.Unmarshal(content, &input))

	_, translated := new(disk.Disk).ApplyRule(input)
	plugins, ok := translated.([]interface{})
	require.True(t, ok)
	require.Len(t, plugins, 1)
	assert.Equal(t,
		[]interface{}{"tmpfs", "devtmpfs", "efivarfs", "tracefs", "squashfs", "overlay"},
		plugins[0].(map[string]interface{})["ignore_fs"])
}
