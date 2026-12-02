// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package configprovider

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/exporter/otlphttpexporter"
	"go.opentelemetry.io/collector/otelcol"
	"go.uber.org/zap"
	"gopkg.in/yaml.v3"

	"github.com/aws/amazon-cloudwatch-agent/service/defaultcomponents"
	"github.com/aws/amazon-cloudwatch-agent/translator/cmdutil"
)

// End-to-end: a config written via ConfigToYamlFile (which strips the null
// batch) resolves with the profiles queue bounded and the batcher off, and
// with the logs and traces requests split by bytes.
func TestProfilesExporterSendingQueueResolved(t *testing.T) {
	factories, err := defaultcomponents.Factories()
	require.NoError(t, err)

	// Golden is raw translator output with the null batch; ConfigToYamlFile strips it.
	golden, err := os.ReadFile(filepath.Join("../../translator/tocwconfig/sampleConfig/opentelemetry", "otlp_otel_config.yaml"))
	require.NoError(t, err)
	var cfgMap map[string]any
	require.NoError(t, yaml.Unmarshal(golden, &cfgMap))

	yamlPath := filepath.Join(t.TempDir(), "otlp_otel_config.yaml")
	require.NoError(t, cmdutil.ConfigToYamlFile(cfgMap, yamlPath))

	providerSettings := GetSettings([]string{yamlPath}, zap.NewNop())
	provider, err := otelcol.NewConfigProvider(providerSettings)
	require.NoError(t, err)
	cfg, err := provider.Get(context.Background(), factories)
	require.NoError(t, err)

	// Profiles exporter: bounded queue, batcher off.
	profilesID := component.MustNewIDWithName("otlp_http", "profiles")
	profiles, ok := cfg.Exporters[profilesID].(*otlphttpexporter.Config)
	require.True(t, ok, "profiles exporter missing or wrong type")
	require.True(t, profiles.QueueConfig.HasValue(), "profiles exporter should have an explicit sending_queue")
	profilesQueue := profiles.QueueConfig.Get()
	assert.EqualValues(t, 100, profilesQueue.QueueSize)
	assert.Equal(t, "requests", profilesQueue.Sizer.String())
	assert.False(t, profilesQueue.BlockOnOverflow, "queue must stay non-blocking")
	assert.False(t, profilesQueue.Batch.HasValue(), "exporter batcher must stay off (null batch stripped on write)")
	assert.Nil(t, profilesQueue.StorageID, "queue must not use persistent storage")
	assert.NoError(t, profiles.Validate())

	// Metrics keep the default queue with the batcher off.
	metricsID := component.MustNewIDWithName("otlp_http", "metrics")
	metrics, ok := cfg.Exporters[metricsID].(*otlphttpexporter.Config)
	require.True(t, ok, "metrics exporter missing or wrong type")
	require.True(t, metrics.QueueConfig.HasValue(), "metrics exporter should keep the default sending_queue")
	assert.EqualValues(t, 1000, metrics.QueueConfig.Get().QueueSize, "metrics queue should keep the factory default")
	assert.False(t, metrics.QueueConfig.Get().Batch.HasValue(), "metrics batcher must stay off")

	// Logs and traces split each request by bytes, without merging requests.
	for name, maxBytes := range map[string]int64{"logs": 614400, "traces": 4194304} {
		id := component.MustNewIDWithName("otlp_http", name)
		exp, ok := cfg.Exporters[id].(*otlphttpexporter.Config)
		require.True(t, ok, "%s exporter missing or wrong type", name)
		require.True(t, exp.QueueConfig.HasValue(), "%s exporter should have a sending_queue", name)
		q := exp.QueueConfig.Get()
		assert.EqualValues(t, 1000, q.QueueSize, "%s queue should keep the factory default size", name)
		assert.Equal(t, "requests", q.Sizer.String(), name)
		assert.False(t, q.BlockOnOverflow, name)
		require.True(t, q.Batch.HasValue(), "%s exporter should split requests by bytes", name)
		b := q.Batch.Get()
		assert.Equal(t, "bytes", b.Sizer.String(), "%s batch sizer must resolve to bytes, not the items default", name)
		assert.EqualValues(t, 0, b.MinSize, "%s batcher must not merge requests", name)
		assert.EqualValues(t, maxBytes, b.MaxSize, name)
		assert.NoError(t, exp.Validate(), name)
	}
}
