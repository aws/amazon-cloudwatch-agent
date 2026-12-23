// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package otel

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/pipeline"
	"go.opentelemetry.io/collector/pipeline/xpipeline"
	servicepipelines "go.opentelemetry.io/collector/service/pipelines"

	"github.com/aws/amazon-cloudwatch-agent/tool/testutil"
	"github.com/aws/amazon-cloudwatch-agent/translator"
	"github.com/aws/amazon-cloudwatch-agent/translator/config"
	"github.com/aws/amazon-cloudwatch-agent/translator/context"
	_ "github.com/aws/amazon-cloudwatch-agent/translator/registerrules"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/agent"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/common"
	pipelinetranslator "github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline/prometheus"
	"github.com/aws/amazon-cloudwatch-agent/translator/util/eksdetector"
)

func TestTranslator(t *testing.T) {
	t.Setenv("SYSTEM_METRICS_ENABLED", "false")
	agent.Global_Config.Region = "us-east-1"
	testutil.SetPrometheusRemoteWriteTestingEnv(t)
	testCases := map[string]struct {
		input           interface{}
		wantErrContains string
		isEKSDataStore  func() eksdetector.IsEKSCache
	}{
		"WithValidConfig": {
			input: map[string]interface{}{
				"agent": map[string]interface{}{
					"debug": true,
				},
				"logs": map[string]interface{}{
					"metrics_collected": map[string]interface{}{
						"kubernetes": map[string]interface{}{
							"cluster_name":           "TestCluster",
							"jmx_container_insights": true,
						},
					},
				},
			},
		},
		"WithEmptyConfig": {
			input:           map[string]interface{}{},
			wantErrContains: "no valid pipelines",
		},
		"WithoutReceivers": {
			input: map[string]interface{}{
				"metrics": map[string]interface{}{},
			},
			wantErrContains: "no valid pipelines",
		},
		"WithMinimalConfig": {
			input: map[string]interface{}{
				"metrics": map[string]interface{}{
					"metrics_collected": map[string]interface{}{
						"cpu": map[string]interface{}{},
					},
				},
			},
		},
		"WithAppSignalsMetricsEnabled": {
			input: map[string]interface{}{
				"logs": map[string]interface{}{
					"metrics_collected": map[string]interface{}{
						"application_signals": map[string]interface{}{},
					},
				},
			},
			isEKSDataStore: eksdetector.TestIsEKSCacheEKS,
		},
		"WithAppSignalsTracesEnabled": {
			input: map[string]interface{}{
				"traces": map[string]interface{}{
					"traces_collected": map[string]interface{}{
						"application_signals": map[string]interface{}{},
					},
				},
			},
			isEKSDataStore: eksdetector.TestIsEKSCacheEKS,
		},
		"WithAppSignalsMetricsAndTracesEnabled": {
			input: map[string]interface{}{
				"logs": map[string]interface{}{
					"metrics_collected": map[string]interface{}{
						"application_signals": map[string]interface{}{},
					},
				},
				"traces": map[string]interface{}{
					"traces_collected": map[string]interface{}{
						"application_signals": map[string]interface{}{},
					},
				},
			},
			isEKSDataStore: eksdetector.TestIsEKSCacheEKS,
		},
		"WithAppSignalsMultipleMetricsReceiversConfig": {
			input: map[string]interface{}{
				"logs": map[string]interface{}{
					"metrics_collected": map[string]interface{}{
						"application_signals": map[string]interface{}{},
						"cpu":                 map[string]interface{}{},
					},
				},
				"traces": map[string]interface{}{
					"traces_collected": map[string]interface{}{
						"application_signals": map[string]interface{}{},
						"otlp":                map[string]interface{}{},
						"otlp2":               map[string]interface{}{},
					},
				},
			},
			isEKSDataStore: eksdetector.TestIsEKSCacheEKS,
		},
		"WithAppSignalsFallbackMetricsEnabled": {
			input: map[string]interface{}{
				"logs": map[string]interface{}{
					"metrics_collected": map[string]interface{}{
						"app_signals": map[string]interface{}{},
					},
				},
			},
			isEKSDataStore: eksdetector.TestIsEKSCacheEKS,
		},
		"WithAppSignalsFallbackTracesEnabled": {
			input: map[string]interface{}{
				"traces": map[string]interface{}{
					"traces_collected": map[string]interface{}{
						"app_signals": map[string]interface{}{},
					},
				},
			},
			isEKSDataStore: eksdetector.TestIsEKSCacheEKS,
		},
		"WithAppSignalsFallbackMetricsAndTracesEnabled": {
			input: map[string]interface{}{
				"logs": map[string]interface{}{
					"metrics_collected": map[string]interface{}{
						"app_signals": map[string]interface{}{},
					},
				},
				"traces": map[string]interface{}{
					"traces_collected": map[string]interface{}{
						"app_signals": map[string]interface{}{},
					},
				},
			},
			isEKSDataStore: eksdetector.TestIsEKSCacheEKS,
		},
		"WithAppSignalsFallbackMultipleMetricsReceiversConfig": {
			input: map[string]interface{}{
				"logs": map[string]interface{}{
					"metrics_collected": map[string]interface{}{
						"app_signals": map[string]interface{}{},
						"cpu":         map[string]interface{}{},
					},
				},
				"traces": map[string]interface{}{
					"traces_collected": map[string]interface{}{
						"app_signals": map[string]interface{}{},
						"otlp":        map[string]interface{}{},
						"otlp2":       map[string]interface{}{},
					},
				},
			},
			isEKSDataStore: eksdetector.TestIsEKSCacheEKS,
		},
		"WithAMPDestinationConfig": {
			input: map[string]interface{}{
				"metrics": map[string]interface{}{
					"metrics_destinations": map[string]interface{}{
						"amp": map[string]interface{}{
							"workspace_id": "ws-12345",
						},
					},
					"metrics_collected": map[string]interface{}{
						"cpu": map[string]interface{}{},
					},
				},
			},
		},
		"WithOutValidatePrometheusConfig": {
			input: map[string]interface{}{
				"metrics": map[string]interface{}{
					"metrics_destinations": map[string]interface{}{
						"amp": map[string]interface{}{
							"workspace_id": "ws-12345",
						},
					},
					"metrics_collected": map[string]interface{}{
						"prometheus": map[string]interface{}{
							"prometheus_config": "missing.yaml",
						},
					},
				},
			},
			wantErrContains: common.ConfigKey(prometheus.MetricsKey, common.PrometheusConfigPathKey),
		},
		"WithJournaldConfig": {
			input: map[string]interface{}{
				"logs": map[string]interface{}{
					"logs_collected": map[string]interface{}{
						"journald": map[string]interface{}{
							"collect_list": []interface{}{
								map[string]interface{}{
									"log_group_name":    "system-logs",
									"log_stream_name":   "journald-stream",
									"retention_in_days": 7,
									"units":             []interface{}{"systemd", "sshd"},
								},
							},
						},
					},
				},
			},
		},
		"WithJournaldAndFilesConfig": {
			input: map[string]interface{}{
				"logs": map[string]interface{}{
					"logs_collected": map[string]interface{}{
						"files": map[string]interface{}{
							"collect_list": []interface{}{
								map[string]interface{}{
									"file_path":      "/var/log/messages",
									"log_group_name": "system-messages",
								},
							},
						},
						"journald": map[string]interface{}{
							"collect_list": []interface{}{
								map[string]interface{}{
									"log_group_name":    "system-logs",
									"log_stream_name":   "journald-stream",
									"retention_in_days": 7,
									"units":             []interface{}{"systemd"},
									"filters": []interface{}{
										map[string]interface{}{
											"type":       "exclude",
											"expression": ".*debug.*",
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
	for name, testCase := range testCases {
		t.Run(name, func(t *testing.T) {
			eksdetector.IsEKS = testCase.isEKSDataStore
			translator.SetTargetPlatform("linux")
			got, err := Translate(testCase.input, "linux")
			if testCase.wantErrContains != "" {
				require.Error(t, err)
				assert.Nil(t, got)
				t.Log(err)
				assert.ErrorContains(t, err, testCase.wantErrContains)
			} else {
				require.NoError(t, err)
				assert.NotNil(t, got)
			}
		})
	}
}

func TestOIDCTokenGatedOnAzureMode(t *testing.T) {
	t.Setenv("SYSTEM_METRICS_ENABLED", "false")
	// Short-circuit cluster-name resolution so the metrics translator does not reach the live
	// ec2:DescribeTags lookup, which hangs on retries and panics off a real EC2 host.
	t.Setenv("K8S_CLUSTER_NAME", "test-cluster")
	testutil.SetPrometheusRemoteWriteTestingEnv(t)
	translator.SetTargetPlatform("linux")
	oidcID := component.MustNewID("oidctoken")

	input := map[string]interface{}{
		"opentelemetry": map[string]interface{}{
			"collect": map[string]interface{}{
				"host_metrics": map[string]interface{}{"metrics_collection_interval": 10},
			},
		},
	}

	testCases := map[string]struct {
		mode           string
		kubernetesMode string
		roleARN        string
		wantOIDC       bool
		wantErr        string
	}{
		// Azure VM and GCE reach AWS only via the oidctoken web-identity chain, so role_arn is mandatory.
		"AzureVMWithRoleARN":    {mode: config.ModeAzureVM, roleARN: "arn:aws:iam::123456789012:role/AzureVMRole", wantOIDC: true},
		"AzureVMMissingRoleARN": {mode: config.ModeAzureVM, roleARN: "", wantErr: "role_arn is required"},
		"GCEWithRoleARN":        {mode: config.ModeGCE, roleARN: "arn:aws:iam::123456789012:role/GCERole", wantOIDC: true},
		"GCEMissingRoleARN":     {mode: config.ModeGCE, roleARN: "", wantErr: "role_arn is required"},
		"EC2NoOIDC":             {mode: config.ModeEC2, roleARN: "", wantOIDC: false},
		// AKS and GKE use the chart's projected SA token (the default web-identity chain), not the oidctoken
		// extension, so no oidctoken is emitted and role_arn is not required.
		"AKSNoOIDC": {mode: config.ModeAzureVM, kubernetesMode: config.ModeAKS, roleARN: "", wantOIDC: false},
		"GKENoOIDC": {mode: config.ModeGCE, kubernetesMode: config.ModeGKE, roleARN: "", wantOIDC: false},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			context.ResetContext()
			t.Cleanup(context.ResetContext)
			context.CurrentContext().SetMode(tc.mode)
			if tc.kubernetesMode != "" {
				context.CurrentContext().SetKubernetesMode(tc.kubernetesMode)
				context.CurrentContext().SetRunInContainer(true)
			}
			agent.Global_Config.Region = "us-west-2"
			agent.Global_Config.Role_arn = tc.roleARN
			t.Cleanup(func() { agent.Global_Config.Region = ""; agent.Global_Config.Role_arn = "" })

			got, err := TranslateWithoutValidation(input, "linux")
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, got)
			_, hasOIDC := got.Extensions[oidcID]
			assert.Equal(t, tc.wantOIDC, hasOIDC)
		})
	}
}

// The entitystore extension hosts the node metadata Lease writer. It is loaded for the JSON config keys as before,
// and additionally on GKE and AKS when the chart's OTel Container Insights pipeline is on (OTEL_CI_VERSION), where the
// JSON config has none of those keys.
func TestEntityStoreForNodeMetadataLease(t *testing.T) {
	t.Setenv("SYSTEM_METRICS_ENABLED", "false")
	t.Setenv("K8S_CLUSTER_NAME", "test-cluster")
	testutil.SetPrometheusRemoteWriteTestingEnv(t)
	translator.SetTargetPlatform("linux")
	entityStoreID := component.MustNewID("entitystore")

	// No metrics, logs or traces key: only the OTel pipeline, as the chart renders it on GKE and AKS.
	otelOnly := map[string]interface{}{
		"opentelemetry": map[string]interface{}{
			"collect": map[string]interface{}{
				"host_metrics": map[string]interface{}{"metrics_collection_interval": 10},
			},
		},
	}
	withLogs := map[string]interface{}{
		"logs": map[string]interface{}{
			"metrics_collected": map[string]interface{}{"kubernetes": map[string]interface{}{}},
		},
		"opentelemetry": otelOnly["opentelemetry"],
	}

	testCases := map[string]struct {
		input          map[string]interface{}
		mode           string
		kubernetesMode string
		roleARN        string
		otelCIVersion  string
		want           bool
	}{
		"GKEWithOTelCI":             {input: otelOnly, mode: config.ModeGCE, kubernetesMode: config.ModeGKE, otelCIVersion: "1.0.0", want: true},
		"AKSWithOTelCI":             {input: otelOnly, mode: config.ModeAzureVM, kubernetesMode: config.ModeAKS, otelCIVersion: "1.0.0", want: true},
		"GKEWithoutOTelCI":          {input: otelOnly, mode: config.ModeGCE, kubernetesMode: config.ModeGKE, want: false},
		"AKSWithoutOTelCI":          {input: otelOnly, mode: config.ModeAzureVM, kubernetesMode: config.ModeAKS, want: false},
		"EKSWithOTelCIUnchanged":    {input: otelOnly, mode: config.ModeEC2, kubernetesMode: config.ModeEKS, otelCIVersion: "1.0.0", want: false},
		"GCEVMUnchanged":            {input: otelOnly, mode: config.ModeGCE, roleARN: "arn:aws:iam::123456789012:role/GCERole", otelCIVersion: "1.0.0", want: false},
		"AzureVMUnchanged":          {input: otelOnly, mode: config.ModeAzureVM, roleARN: "arn:aws:iam::123456789012:role/AzureVMRole", otelCIVersion: "1.0.0", want: false},
		"GKEWithLogsKeyStillLoaded": {input: withLogs, mode: config.ModeGCE, kubernetesMode: config.ModeGKE, want: true},
		"GKEWithBothLoadedOnce":     {input: withLogs, mode: config.ModeGCE, kubernetesMode: config.ModeGKE, otelCIVersion: "1.0.0", want: true},
		"EKSWithLogsKeyStillLoaded": {input: withLogs, mode: config.ModeEC2, kubernetesMode: config.ModeEKS, want: true},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			context.ResetContext()
			t.Cleanup(context.ResetContext)
			t.Setenv("OTEL_CI_VERSION", tc.otelCIVersion)
			context.CurrentContext().SetMode(tc.mode)
			if tc.kubernetesMode != "" {
				context.CurrentContext().SetKubernetesMode(tc.kubernetesMode)
				context.CurrentContext().SetRunInContainer(true)
			}
			agent.Global_Config.Region = "us-west-2"
			agent.Global_Config.Role_arn = tc.roleARN
			t.Cleanup(func() { agent.Global_Config.Region = ""; agent.Global_Config.Role_arn = "" })

			got, err := TranslateWithoutValidation(tc.input, "linux")
			require.NoError(t, err)
			require.NotNil(t, got)
			_, hasEntityStore := got.Extensions[entityStoreID]
			assert.Equal(t, tc.want, hasEntityStore)
			assert.LessOrEqual(t, countExtensionsOfType(got.Extensions, "entitystore"), 1, "the extension is added at most once")
		})
	}
}

// The chart's agent config on GKE and AKS with only the OTel Container Insights pipeline is just the agent section,
// which yields no pipelines. The extension must still be produced there, and nowhere else.
func TestEntityStoreForNodeMetadataLeaseAgentOnlyConfig(t *testing.T) {
	t.Setenv("K8S_CLUSTER_NAME", "test-cluster")
	translator.SetTargetPlatform("linux")
	agentOnly := map[string]interface{}{"agent": map[string]interface{}{"region": "us-east-1"}}

	testCases := map[string]struct {
		mode           string
		kubernetesMode string
		otelCIVersion  string
		want           bool
	}{
		"GKEWithOTelCI":    {mode: config.ModeGCE, kubernetesMode: config.ModeGKE, otelCIVersion: "1.0.0", want: true},
		"AKSWithOTelCI":    {mode: config.ModeAzureVM, kubernetesMode: config.ModeAKS, otelCIVersion: "1.0.0", want: true},
		"GKEWithoutOTelCI": {mode: config.ModeGCE, kubernetesMode: config.ModeGKE},
		"EKSWithOTelCI":    {mode: config.ModeEC2, kubernetesMode: config.ModeEKS, otelCIVersion: "1.0.0"},
		"GCEVM":            {mode: config.ModeGCE, otelCIVersion: "1.0.0"},
		"AzureVM":          {mode: config.ModeAzureVM, otelCIVersion: "1.0.0"},
	}

	for name, tc := range testCases {
		t.Run(name, func(t *testing.T) {
			context.ResetContext()
			t.Cleanup(context.ResetContext)
			t.Setenv("OTEL_CI_VERSION", tc.otelCIVersion)
			context.CurrentContext().SetMode(tc.mode)
			if tc.kubernetesMode != "" {
				context.CurrentContext().SetKubernetesMode(tc.kubernetesMode)
				context.CurrentContext().SetRunInContainer(true)
			}
			agent.Global_Config.Region = "us-east-1"
			t.Cleanup(func() { agent.Global_Config.Region = "" })

			got, err := TranslateWithoutValidation(agentOnly, "linux")
			if !tc.want {
				require.Error(t, err)
				assert.ErrorIs(t, err, pipelinetranslator.ErrNoPipelines)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, got)
			assert.Contains(t, got.Extensions, component.MustNewID("entitystore"))
			assert.NotEmpty(t, got.Service.Pipelines, "a service needs a pipeline to start")
		})
	}
}

func countExtensionsOfType(extensions map[component.ID]component.Config, typ string) int {
	n := 0
	for id := range extensions {
		if id.Type().String() == typ {
			n++
		}
	}
	return n
}

type testTranslator struct {
	id      pipeline.ID
	version int
}

func (t testTranslator) Translate(_ *confmap.Conf) (*common.ComponentTranslators, error) {
	return nil, nil
}

func (t testTranslator) ID() pipeline.ID {
	return t.id
}

var _ common.PipelineTranslator = (*testTranslator)(nil)

func TestRegisterPipeline(t *testing.T) {

	original := &testTranslator{id: pipeline.NewID(pipeline.SignalLogs), version: 1}
	tm := common.NewTranslatorMap[*common.ComponentTranslators](original)
	assert.Equal(t, 0, registry.Len())

	first := &testTranslator{id: pipeline.NewID(pipeline.SignalLogs), version: 2}
	second := &testTranslator{id: pipeline.NewID(pipeline.SignalLogs), version: 3}
	RegisterPipeline(first, second)
	assert.Equal(t, 1, registry.Len())

	tm.Merge(registry)
	got, ok := tm.Get(pipeline.NewID(pipeline.SignalLogs))
	assert.True(t, ok)
	assert.Equal(t, second.version, got.(*testTranslator).version)
	assert.NotEqual(t, first.version, got.(*testTranslator).version)
	assert.NotEqual(t, original.version, got.(*testTranslator).version)
}

func TestTranslatorWithAppSignalsConnectors(t *testing.T) {
	t.Setenv("SYSTEM_METRICS_ENABLED", "false")
	agent.Global_Config.Region = "us-east-1"
	testutil.SetPrometheusRemoteWriteTestingEnv(t)
	eksdetector.IsEKS = eksdetector.TestIsEKSCacheEKS

	input := map[string]interface{}{
		"logs": map[string]interface{}{
			"metrics_collected": map[string]interface{}{
				"application_signals": map[string]interface{}{},
			},
		},
	}

	translator.SetTargetPlatform("linux")
	got, err := Translate(input, "linux")
	require.NoError(t, err)
	require.NotNil(t, got)

	// Verify connectors are populated
	assert.NotEmpty(t, got.Connectors)

	// Verify metrics routing connector exists
	found := false
	for id := range got.Connectors {
		if id.Type().String() == "routing" {
			found = true
			break
		}
	}
	assert.True(t, found, "expected routing connector in config")

	// Verify metrics pipelines reference the connector
	metricsRoute := pipeline.NewIDWithName(pipeline.SignalMetrics, "application_signals_metrics_route")
	assert.Contains(t, got.Service.Pipelines, metricsRoute)
}

func TestHasProfilesPipeline(t *testing.T) {
	assert.False(t, hasProfilesPipeline(nil))
	assert.False(t, hasProfilesPipeline(servicepipelines.Config{
		pipeline.NewIDWithName(pipeline.SignalMetrics, "host"): {},
		pipeline.NewIDWithName(pipeline.SignalLogs, "emf"):     {},
	}))
	assert.True(t, hasProfilesPipeline(servicepipelines.Config{
		pipeline.NewIDWithName(pipeline.SignalMetrics, "host"):   {},
		pipeline.NewIDWithName(xpipeline.SignalProfiles, "otlp"): {},
	}))
}
