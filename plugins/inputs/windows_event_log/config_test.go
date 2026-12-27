// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package windows_event_log

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGetStateManagerConfigLegacyState(t *testing.T) {
	plugin := Plugin{FileStateFolder: t.TempDir()}
	ec := EventConfig{LogGroupName: "MyGroup", LogStreamName: "MyStream", Name: "System"}
	cfg, err := getStateManagerConfig(&plugin, &ec)
	assert.NoError(t, err)
	assert.Equal(t, "MyGroup_MyStream_System", cfg.Name)
	assert.Equal(t, "MyGroup", cfg.LegacyName)
	assert.True(t, cfg.KeepLegacyOnTruncation)
}

func TestGetStateManagerConfigsSharedLegacyPath(t *testing.T) {
	plugin := Plugin{
		FileStateFolder: t.TempDir(),
		Events: []EventConfig{
			{LogGroupName: "MyGroup", LogStreamName: "MyStream", Name: "a b"},
			{LogGroupName: "MyGroup", LogStreamName: "MyStream", Name: "a_b"},
			{LogGroupName: "MyGroup", LogStreamName: "MyStream", Name: "System"},
		},
	}
	cfgs, err := getStateManagerConfigs(&plugin)
	assert.NoError(t, err)
	assert.Len(t, cfgs, 3)
	assert.Equal(t, "", cfgs[0].LegacyName)
	assert.Equal(t, "", cfgs[1].LegacyName)
	assert.Equal(t, "MyGroup", cfgs[2].LegacyName)
	assert.NotEqual(t, cfgs[0].StateFilePath(), cfgs[1].StateFilePath())
}
