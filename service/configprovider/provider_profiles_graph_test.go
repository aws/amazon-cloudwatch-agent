// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package configprovider

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/featuregate"
	"go.opentelemetry.io/collector/otelcol"
	"go.opentelemetry.io/collector/pipeline"
	"go.opentelemetry.io/collector/pipeline/xpipeline"
	"go.opentelemetry.io/collector/service"
	"go.uber.org/zap"
	"gopkg.in/yaml.v3"

	"github.com/aws/amazon-cloudwatch-agent/internal/featuregates"
	"github.com/aws/amazon-cloudwatch-agent/service/defaultcomponents"
	"github.com/aws/amazon-cloudwatch-agent/translator/cmdutil"
)

// Fails if the agent's registered factories cannot build every component in profiles/otlp for profiles.
func TestProfilesPipelineGraphBuilds(t *testing.T) {
	reg := featuregate.GlobalRegistry()
	gate := false
	reg.VisitAll(func(g *featuregate.Gate) {
		if g.ID() == featuregates.ProfilesSupportGateID {
			gate = g.IsEnabled()
		}
	})
	require.NoError(t, featuregates.Enable(reg, featuregates.ProfilesSupportGateID))
	t.Cleanup(func() {
		if featuregates.CanEnable(reg, featuregates.ProfilesSupportGateID) {
			_ = reg.Set(featuregates.ProfilesSupportGateID, gate)
		}
	})

	factories, err := defaultcomponents.Factories()
	require.NoError(t, err)

	for _, golden := range []string{"otlp_otel_config.yaml", "default_otel_config.yaml"} {
		t.Run(golden, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("../../translator/tocwconfig/sampleConfig/opentelemetry", golden))
			require.NoError(t, err)
			var cfgMap map[string]any
			require.NoError(t, yaml.Unmarshal(raw, &cfgMap))
			yamlPath := filepath.Join(t.TempDir(), golden)
			require.NoError(t, cmdutil.ConfigToYamlFile(cfgMap, yamlPath))

			provider, err := otelcol.NewConfigProvider(GetSettings([]string{yamlPath}, zap.NewNop()))
			require.NoError(t, err)
			cfg, err := provider.Get(context.Background(), factories)
			require.NoError(t, err)
			_, ok := cfg.Service.Pipelines[pipeline.NewIDWithName(xpipeline.SignalProfiles, "otlp")]
			require.True(t, ok, "golden has no profiles/otlp pipeline")

			require.NoError(t, confmap.Validate(cfg))
			require.NoError(t, service.Validate(context.Background(), service.Settings{
				BuildInfo:           component.NewDefaultBuildInfo(),
				ReceiversConfigs:    cfg.Receivers,
				ReceiversFactories:  factories.Receivers,
				ProcessorsConfigs:   cfg.Processors,
				ProcessorsFactories: factories.Processors,
				ExportersConfigs:    cfg.Exporters,
				ExportersFactories:  factories.Exporters,
				ConnectorsConfigs:   cfg.Connectors,
				ConnectorsFactories: factories.Connectors,
			}, cfg.Service))
		})
	}
}
