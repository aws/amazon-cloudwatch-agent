// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package opentelemetry

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/exporter/otlphttpexporter"
	"go.opentelemetry.io/collector/processor/batchprocessor"

	"github.com/aws/amazon-cloudwatch-agent/translator/translate/agent"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/common"
)

// The logs endpoint rejects a request over 1 MB and the traces endpoint a
// request with 10,000 or more spans, dropping the whole batch. Each pipeline
// must cap its batch by count and its export requests by bytes.
func TestBaseLogsAndTracesRequestLimits(t *testing.T) {
	prevRegion := agent.Global_Config.Region
	agent.Global_Config.Region = "us-west-2"
	t.Cleanup(func() { agent.Global_Config.Region = prevRegion })

	conf := confmap.NewFromStringMap(map[string]any{
		"opentelemetry": map[string]any{
			"collect": map[string]any{
				"otlp": map[string]any{},
			},
		},
	})
	testCases := map[string]struct {
		translator common.PipelineTranslator
		batchID    string
		exporterID string
		maxItems   uint32
		maxBytes   int64
	}{
		"logs":   {NewBaseLogsTranslator(), "batch/opentelemetry_logs", "otlp_http/logs", 1000, 614400},
		"traces": {NewBaseTracesTranslator(), "batch/opentelemetry_traces", "otlp_http/traces", 5000, 4194304},
	}
	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			got, err := tc.translator.Translate(conf)
			require.NoError(t, err)

			var batchCfg *batchprocessor.Config
			for _, id := range got.Processors.Keys() {
				if id.String() == tc.batchID {
					bt, _ := got.Processors.Get(id)
					cfg, err := bt.Translate(conf)
					require.NoError(t, err)
					batchCfg = cfg.(*batchprocessor.Config)
				}
			}
			require.NotNil(t, batchCfg, "%s missing", tc.batchID)
			assert.EqualValues(t, tc.maxItems, batchCfg.SendBatchSize)
			assert.EqualValues(t, tc.maxItems, batchCfg.SendBatchMaxSize)
			assert.Less(t, batchCfg.SendBatchMaxSize, uint32(10000))

			var expCfg *otlphttpexporter.Config
			for _, id := range got.Exporters.Keys() {
				if id.String() == tc.exporterID {
					et, _ := got.Exporters.Get(id)
					cfg, err := et.Translate(conf)
					require.NoError(t, err)
					expCfg = cfg.(*otlphttpexporter.Config)
				}
			}
			require.NotNil(t, expCfg, "%s missing", tc.exporterID)
			require.True(t, expCfg.QueueConfig.HasValue())
			require.True(t, expCfg.QueueConfig.Get().Batch.HasValue(), "%s must split requests by bytes", tc.exporterID)
			b := expCfg.QueueConfig.Get().Batch.Get()
			assert.Equal(t, "bytes", b.Sizer.String())
			assert.EqualValues(t, 0, b.MinSize)
			assert.EqualValues(t, tc.maxBytes, b.MaxSize)
		})
	}
}
