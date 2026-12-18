// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package prometheus

import (
	"testing"

	"github.com/prometheus/common/promslog"
	"github.com/prometheus/prometheus/config"
	"github.com/prometheus/prometheus/model/relabel"
	"github.com/stretchr/testify/require"
)

// With the target allocator, relabelScrapeConfigs runs on every reload tick
// on the same *config.Config. It must add the saved-label rules once, not once per tick.
func TestRelabelScrapeConfigsIsIdempotent(t *testing.T) {
	userRule := &relabel.Config{}
	userMetricRule := &relabel.Config{}
	cfg := &config.Config{ScrapeConfigs: []*config.ScrapeConfig{{
		JobName:              "app-metrics",
		RelabelConfigs:       []*relabel.Config{userRule},
		MetricRelabelConfigs: []*relabel.Config{userMetricRule},
	}}}

	for range 3 {
		relabelScrapeConfigs(cfg, promslog.NewNopLogger())
	}

	sc := cfg.ScrapeConfigs[0]
	require.Len(t, sc.RelabelConfigs, 3)
	require.Equal(t, savedScrapeJobLabel, sc.RelabelConfigs[0].TargetLabel)
	require.Same(t, userRule, sc.RelabelConfigs[2])
	require.Len(t, sc.MetricRelabelConfigs, 2)
	require.Equal(t, savedScrapeNameLabel, sc.MetricRelabelConfigs[0].TargetLabel)
	require.Same(t, userMetricRule, sc.MetricRelabelConfigs[1])
}
