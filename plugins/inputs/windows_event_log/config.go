// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package windows_event_log

import (
	"errors"
	"os"

	"github.com/influxdata/telegraf"

	"github.com/aws/amazon-cloudwatch-agent/internal/logscommon"
	"github.com/aws/amazon-cloudwatch-agent/internal/state"
	"github.com/aws/amazon-cloudwatch-agent/logs"
	"github.com/aws/amazon-cloudwatch-agent/plugins/inputs/windows_event_log/wineventlog"
)

const stateQueueSize = 100

type EventConfig struct {
	Name          string                     `toml:"event_name"`
	Levels        []string                   `toml:"event_levels"`
	EventIDs      []int                      `toml:"event_ids"`
	Filters       []*wineventlog.EventFilter `toml:"filters"`
	RenderFormat  string                     `toml:"event_format"`
	BatchReadSize int                        `toml:"batch_read_size"`
	LogGroupName  string                     `toml:"log_group_name"`
	LogStreamName string                     `toml:"log_stream_name"`
	LogGroupClass string                     `toml:"log_group_class"`
	Destination   string                     `toml:"destination"`
	Retention     int32                      `toml:"retention_in_days"`
}
type Plugin struct {
	FileStateFolder string          `toml:"file_state_folder"`
	Events          []EventConfig   `toml:"event_config"`
	Destination     string          `toml:"destination"`
	MaxPersistState int             `toml:"max_persist_state"`
	Log             telegraf.Logger `toml:"-"`

	newEvents []logs.LogSrc //nolint:unused
}

func getStateManagerConfigs(plugin *Plugin) ([]state.ManagerConfig, error) {
	cfgs := make([]state.ManagerConfig, len(plugin.Events))
	for i := range plugin.Events {
		var err error
		if cfgs[i], err = getStateManagerConfig(plugin, &plugin.Events[i]); err != nil {
			return nil, err
		}
	}
	state.ClearSharedLegacyNames(cfgs)
	return cfgs, nil
}

func getStateManagerConfig(plugin *Plugin, ec *EventConfig) (state.ManagerConfig, error) {
	var cfg state.ManagerConfig
	if plugin.FileStateFolder == "" {
		return cfg, errors.New("empty FileStateFolder")
	}
	err := os.MkdirAll(plugin.FileStateFolder, 0755)
	if err != nil {
		return cfg, err
	}
	return state.ManagerConfig{
		StateFileDir:           plugin.FileStateFolder,
		StateFilePrefix:        logscommon.WindowsEventLogPrefix,
		Name:                   ec.LogGroupName + "_" + ec.LogStreamName + "_" + ec.Name,
		QueueSize:              stateQueueSize,
		MaxPersistedItems:      max(1, plugin.MaxPersistState),
		LegacyName:             ec.LogGroupName,
		KeepLegacyOnTruncation: true,
	}, nil
}
