// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build windows
// +build windows

package windows_event_log

import (
	"sync"
	"time"

	"github.com/influxdata/telegraf"
	"github.com/influxdata/telegraf/plugins/inputs"

	"github.com/aws/amazon-cloudwatch-agent/internal/state"
	"github.com/aws/amazon-cloudwatch-agent/logs"
	"github.com/aws/amazon-cloudwatch-agent/plugins/inputs/windows_event_log/wineventlog"
)

const forcePullInterval = 250 * time.Millisecond

var startOnlyOnce sync.Once

func (s *Plugin) Description() string {
	return "A plugin to collect Windows event logs"
}

func (s *Plugin) SampleConfig() string {
	return `
	file_state_folder = "c:\\path\\to\\state\\folder"

	[[inputs.windows_event_log.event_config]]
	event_name = "System"
	event_levels = ["2", "3"]
	event_ids = [1001, 1002]
	batch_read_size = 1
	log_group_name = "System"
	log_stream_name = "STREAM_NAME"
	destination = "cloudwatchlogs"
	`
}

func (s *Plugin) Gather(acc telegraf.Accumulator) (err error) {
	return nil
}

func (s *Plugin) FindLogSrc() []logs.LogSrc {
	events := s.newEvents
	s.newEvents = nil
	return events
}

/**
 * We can do any initialization in this method.
 */
func (s *Plugin) Start(acc telegraf.Accumulator) error {
	alreadyRan := true
	startOnlyOnce.Do(func() {
		alreadyRan = false
	})
	if alreadyRan {
		return nil
	}

	stateManagerCfgs, err := getStateManagerConfigs(s)
	if err != nil {
		return err
	}

	monitor := newServiceMonitor()
	for i, eventConfig := range s.Events {
		stateManager := state.NewFileRangeManager(stateManagerCfgs[i])
		destination := eventConfig.Destination
		if destination == "" {
			destination = s.Destination
		}
		eventLog := wineventlog.NewEventLog(
			eventConfig.Name,
			eventConfig.Levels,
			eventConfig.EventIDs,
			eventConfig.Filters,
			eventConfig.LogGroupName,
			eventConfig.LogStreamName,
			eventConfig.RenderFormat,
			destination,
			stateManager,
			eventConfig.BatchReadSize,
			eventConfig.Retention,
			eventConfig.LogGroupClass,
		)
		if err := eventLog.Init(); err != nil {
			return err
		}
		monitor.addListener(eventLog.ResubscribeCh())
		s.newEvents = append(s.newEvents, eventLog)
	}
	go monitor.start()
	return nil
}

func (s *Plugin) Stop() {
}

func init() {
	inputs.Add("windows_event_log", func() telegraf.Input { return &Plugin{} })
}
