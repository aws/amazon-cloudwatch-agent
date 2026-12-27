// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package provider

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/aws/amazon-cloudwatch-agent/cfg/envconfig"
	"github.com/aws/amazon-cloudwatch-agent/extension/agenthealth/handler/stats/agent"
)

func TestFlagStatsLinkFlags(t *testing.T) {
	fs := agent.UsageFlags()
	fs.Reset()
	t.Cleanup(fs.Reset)
	p := &flagStats{flagSet: fs, intervalStats: newIntervalStats(time.Hour)}
	p.update()
	assert.Nil(t, p.getStats().SymlinkDenied)
	assert.Nil(t, p.getStats().HardlinkSuspect)
	fs.Set(agent.FlagSymlinkDenied)
	fs.Set(agent.FlagHardlinkSuspect)
	p.update()
	got := p.getStats()
	assert.Equal(t, 1, *got.SymlinkDenied)
	assert.Equal(t, 1, *got.HardlinkSuspect)
}

func TestFlagStats(t *testing.T) {
	t.Skip("stat provider tests are flaky. disable until fix is available")
	t.Setenv(envconfig.RunInContainer, envconfig.TrueValue)
	fs := newFlagStats(agent.UsageFlags(), time.Microsecond)
	got := fs.getStats()
	assert.Nil(t, got.SharedConfigFallback)
	assert.NotNil(t, got.RunningInContainer)
	assert.Equal(t, 1, *got.RunningInContainer)
	fs.flagSet.Set(agent.FlagSharedConfigFallback)
	// the previously returned snapshot is not updated retroactively
	assert.Nil(t, got.SharedConfigFallback)
	got = fs.getStats()
	assert.NotNil(t, got.SharedConfigFallback)
	assert.Equal(t, 1, *got.SharedConfigFallback)
	fs.flagSet.SetValue(agent.FlagMode, "test")
	got = fs.getStats()
	assert.NotNil(t, got.Mode)
	assert.Equal(t, "test", *got.Mode)
}
