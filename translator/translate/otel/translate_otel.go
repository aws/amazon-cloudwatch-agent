// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package otel

import (
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/config/configtelemetry"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/featuregate"
	"go.opentelemetry.io/collector/otelcol"
	"go.opentelemetry.io/collector/pipeline"
	"go.opentelemetry.io/collector/pipeline/xpipeline"
	"go.opentelemetry.io/collector/service"
	servicepipelines "go.opentelemetry.io/collector/service/pipelines"
	"go.opentelemetry.io/collector/service/telemetry/otelconftelemetry"
	otelconfig "go.opentelemetry.io/contrib/otelconf/v0.3.0"
	"go.uber.org/multierr"
	"go.uber.org/zap/zapcore"

	"github.com/aws/amazon-cloudwatch-agent/cfg/envconfig"
	"github.com/aws/amazon-cloudwatch-agent/internal/featuregates"
	translatorconfig "github.com/aws/amazon-cloudwatch-agent/translator/config"
	"github.com/aws/amazon-cloudwatch-agent/translator/context"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/agent"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/common"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/extension/entitystore"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/extension/oidctoken"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/extension/selftelemetry"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/extension/server"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/extension/sigv4auth"
	pipelinetranslator "github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline/applicationsignals"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline/containerinsights"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline/containerinsightsjmx"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline/emf_logs"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline/host"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline/jmx"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline/journald"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline/nop"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline/opentelemetry"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline/prometheus"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline/systemmetrics"
	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/pipeline/xray"
	translateutil "github.com/aws/amazon-cloudwatch-agent/translator/translate/util"
	"github.com/aws/amazon-cloudwatch-agent/translator/util/ecsutil"
)

var registry = common.NewTranslatorMap[*common.ComponentTranslators, pipeline.ID]()

// needsNodeMetadataLease reports whether this agent runs on a GKE or AKS node with the OTel Container Insights
// pipeline (OTEL_CI_VERSION is set by the chart). The extension then publishes the node's metadata as a Lease for
// the cluster scraper to attach to kube-state-metrics series. EKS and EC2 (mode ec2) are not affected, and neither
// are plain GCE and Azure VMs, which have no Kubernetes mode.
func needsNodeMetadataLease() bool {
	ctx := context.CurrentContext()
	if ctx.KubernetesMode() == "" || os.Getenv(envconfig.OtelCIVersion) == "" {
		return false
	}
	switch ctx.Mode() {
	case translatorconfig.ModeGCE, translatorconfig.ModeAzureVM:
		return true
	}
	return false
}

func RegisterPipeline(translators ...pipelinetranslator.Translator) {
	for _, translator := range translators {
		registry.Set(translator)
	}
}

// Translate converts a JSON config into an OTEL config.
func Translate(jsonConfig interface{}, os string) (*otelcol.Config, error) {
	return translateInternal(jsonConfig, os, true)
}

// TranslateWithoutValidation is like Translate but skips config validation.
// Use in tests where filesystem-dependent validation (e.g. token files) would fail.
func TranslateWithoutValidation(jsonConfig interface{}, os string) (*otelcol.Config, error) {
	return translateInternal(jsonConfig, os, false)
}

func translateInternal(jsonConfig interface{}, os string, validate bool) (*otelcol.Config, error) {
	m, ok := jsonConfig.(map[string]interface{})
	if !ok {
		return nil, errors.New("invalid json config")
	}
	conf := confmap.NewFromStringMap(m)

	if conf.IsSet("csm") {
		log.Printf("W! CSM has already been deprecated")
	}

	translators := common.NewTranslatorMap[*common.ComponentTranslators, pipeline.ID]()
	metricsHostTranslators, err := host.NewTranslators(conf, host.MetricsKey, os)
	if err != nil {
		return nil, err
	}
	translators.Merge(metricsHostTranslators)
	logsHostTranslators, err := host.NewTranslators(conf, host.LogsKey, os)
	if err != nil {
		return nil, err
	}
	translators.Merge(logsHostTranslators)
	containerInsightsTranslators := containerinsights.NewTranslators(conf)
	translators.Merge(containerInsightsTranslators)
	translators.Merge(applicationsignals.NewTranslators(conf, pipeline.SignalTraces))
	translators.Merge(applicationsignals.NewTranslators(conf, pipeline.SignalMetrics))
	translators.Merge(applicationsignals.NewTranslators(conf, pipeline.SignalLogs))

	translators.Merge(prometheus.NewTranslators(conf))
	translators.Set(emf_logs.NewTranslator())
	translators.Set(xray.NewTranslator())
	translators.Set(containerinsightsjmx.NewTranslator())
	translators.Merge(jmx.NewTranslators(conf))
	translators.Set(systemmetrics.NewTranslator())
	translators.Merge(opentelemetry.NewTranslators(conf))
	translators.Merge(journald.NewTranslators(conf))
	translators.Merge(registry)
	pipelines, err := pipelinetranslator.NewTranslator(translators).Translate(conf)
	if err != nil {
		translators.Set(nop.NewTranslator())
		pipelines, err = pipelinetranslator.NewTranslator(translators).Translate(conf)
		if err != nil {
			return nil, err
		}
	}
	// ECS is not in scope for entity association, so we only add the entity store in non ECS platforms.
	// Only add entitystore when pipelines that use the awsentity processor are present.
	// The node metadata Lease writer lives in the entitystore extension. On GKE and AKS the OTel Container Insights
	// pipeline needs it even when the JSON config has none of those keys.
	if !ecsutil.GetECSUtilSingleton().IsECS() && (conf.IsSet(common.MetricsKey) || conf.IsSet(common.LogsKey) || conf.IsSet(common.TracesKey) || needsNodeMetadataLease()) {
		pipelines.Translators.Extensions.Set(entitystore.NewTranslator())
	}
	if context.CurrentContext().KubernetesMode() != "" {
		pipelines.Translators.Extensions.Set(server.NewTranslator())
	}

	// Emit oidctoken only when a sigv4auth extension consumes it; that web-identity path needs role_arn.
	if agent.RequiresOIDCToken() && hasSigv4auth(pipelines.Translators.Extensions) {
		if agent.Global_Config.Role_arn == "" {
			return nil, errors.New("credentials.role_arn is required on Azure VM / GCE for the oidctoken web-identity credential chain")
		}
		pipelines.Translators.Extensions.Set(oidctoken.NewTranslator())
	}

	if selftelemetry.Enabled(conf) {
		pipelines.Translators.Extensions.Set(selftelemetry.NewTranslator())
	}

	cfg := &otelcol.Config{
		Receivers:  map[component.ID]component.Config{},
		Exporters:  map[component.ID]component.Config{},
		Processors: map[component.ID]component.Config{},
		Connectors: map[component.ID]component.Config{},
		Extensions: map[component.ID]component.Config{},
		Service: service.Config{
			Telemetry: &otelconftelemetry.Config{
				Logs:     getLoggingConfig(conf),
				Metrics:  getSelfTelemetryConfig(conf),
				Traces:   otelconftelemetry.TracesConfig{Level: configtelemetry.LevelNone},
				Resource: getSelfTelemetryResource(conf),
			},
			Pipelines:  pipelines.Pipelines,
			Extensions: pipelines.Translators.Extensions.Keys(),
		},
	}
	if err = build(conf, cfg, pipelines.Translators); err != nil {
		return nil, fmt.Errorf("unable to build components in pipeline: %w", err)
	}
	if hasProfilesPipeline(pipelines.Pipelines) {
		if err = featuregates.Enable(featuregate.GlobalRegistry(), featuregates.ProfilesSupportGateID); err != nil {
			return nil, fmt.Errorf("unable to enable %s feature gate: %w", featuregates.ProfilesSupportGateID, err)
		}
	}
	if validate {
		if err = confmap.Validate(cfg); err != nil {
			return nil, fmt.Errorf("invalid otel config: %w", err)
		}
	}
	return cfg, nil
}

func hasProfilesPipeline(cfg servicepipelines.Config) bool {
	for id := range cfg {
		if id.Signal() == xpipeline.SignalProfiles {
			return true
		}
	}
	return false
}

// hasSigv4auth reports whether a sigv4auth extension is present, i.e. some pipeline will consume the oidctoken file.
func hasSigv4auth(extensions common.ComponentTranslatorMap) bool {
	for _, id := range extensions.Keys() {
		if id.Type() == sigv4auth.Type() {
			return true
		}
	}
	return false
}

// getSelfTelemetryConfig turns the root self_telemetry block into the collector's own metrics reader.
// The suffix and scope options are off so prometheus names survive the round trip through the SDK,
// keeping series such as prometheus_target_scrape_pool_targets recognizable to a scraper.
func getSelfTelemetryConfig(conf *confmap.Conf) otelconftelemetry.MetricsConfig {
	if !selftelemetry.Enabled(conf) {
		return otelconftelemetry.MetricsConfig{Level: configtelemetry.LevelNone}
	}
	host, port := selftelemetry.Host, selftelemetry.Port(conf)
	without := true
	return otelconftelemetry.MetricsConfig{
		Level: configtelemetry.LevelBasic,
		MeterProvider: otelconfig.MeterProvider{
			Readers: []otelconfig.MetricReader{{
				Pull: &otelconfig.PullMetricReader{
					Exporter: otelconfig.PullMetricExporter{
						Prometheus: &otelconfig.Prometheus{
							Host:              &host,
							Port:              &port,
							WithoutScopeInfo:  &without,
							WithoutTypeSuffix: &without,
							WithoutUnits:      &without,
							// Promote the node resource attribute onto every series as a constant label,
							// so a DaemonSet's identical series stay distinct per node.
							WithResourceConstantLabels: &otelconfig.IncludeExclude{
								Included: []string{selftelemetry.NodeNameLabel},
							},
						},
					},
				},
			}},
		},
	}
}

// getSelfTelemetryResource tags all self telemetry with the node name via the collector's own
// resource mechanism. The env ref is expanded per pod by the config provider's expandconverter, so
// the same generated config yields a distinct node label on every node with no per-pod rendering.
func getSelfTelemetryResource(conf *confmap.Conf) otelconftelemetry.ResourceConfig {
	if !selftelemetry.Enabled(conf) {
		return otelconftelemetry.ResourceConfig{}
	}
	// NodeName = per-host identity: K8s uses the K8S_NODE_NAME env ref; off-K8s the EC2 {instance_id},
	// falling back to {hostname} when not on EC2 so non-EC2 hosts don't collide on i-UNKNOWN.
	nodeName := selftelemetry.NodeNameEnvRef
	if context.CurrentContext().KubernetesMode() == "" {
		md := translateutil.GetMetadataInfo(translateutil.Ec2MetadataInfoProvider)
		nodeName = translateutil.ResolvePlaceholder("{instance_id}", md)
		if nodeName == translateutil.UnknownInstanceID {
			nodeName = translateutil.ResolvePlaceholder("{hostname}", md)
		}
	}
	var res otelconftelemetry.ResourceConfig
	res.Attributes = []otelconfig.AttributeNameValue{{Name: selftelemetry.NodeNameLabel, Value: nodeName}}
	return res
}

// parseAgentLogLevel returns the logging level from the JSON config, or the
// default value.
func parseAgentLogLevel(conf *confmap.Conf) zapcore.Level {
	// "quiet" takes precedence over "debug" in Telegraf.
	v, _ := common.GetBool(conf, common.ConfigKey("agent", "quiet"))
	if v {
		return zapcore.ErrorLevel
	}
	v, _ = common.GetBool(conf, common.ConfigKey("agent", "debug"))
	if v {
		return zapcore.DebugLevel
	}
	return zapcore.InfoLevel
}

// getLoggingConfig uses the given JSON config to determine the correct
// logging configuration that should go in the YAML.
func getLoggingConfig(conf *confmap.Conf) otelconftelemetry.LogsConfig {
	var outputPaths []string
	filename := context.CurrentContext().GetAgentLogFile()
	// A slice with an empty string causes OTEL issues, so avoid it.
	if filename != "" {
		outputPaths = []string{filename}
	}
	logLevel := parseAgentLogLevel(conf)
	return otelconftelemetry.LogsConfig{
		OutputPaths: outputPaths,
		Level:       logLevel,
		Encoding:    common.Console,
		// enabled by default with 10 second tick
		Sampling: &otelconftelemetry.LogsSamplingConfig{
			Enabled:    true,
			Initial:    2,
			Thereafter: 500,
			Tick:       10 * time.Second,
		},
	}
}

// build uses the pipelines and extensions defined in the config to build the components.
func build(conf *confmap.Conf, cfg *otelcol.Config, translators common.ComponentTranslators) error {
	errs := buildConnectors(conf, cfg, translators)
	errs = multierr.Append(errs, buildComponents(conf, cfg.Service.Extensions, cfg.Extensions, translators.Extensions.Get))
	for _, p := range cfg.Service.Pipelines {
		errs = multierr.Append(errs, buildComponents(conf, p.Receivers, cfg.Receivers, translators.Receivers.Get, cfg.Connectors))
		errs = multierr.Append(errs, buildComponents(conf, p.Processors, cfg.Processors, translators.Processors.Get))
		errs = multierr.Append(errs, buildComponents(conf, p.Exporters, cfg.Exporters, translators.Exporters.Get, cfg.Connectors))
	}
	return errs
}

// buildConnectors builds connector configs. Connectors appear as exporters in source
// pipelines and receivers in destination pipelines, so we look in both places.
func buildConnectors(conf *confmap.Conf, cfg *otelcol.Config, translators common.ComponentTranslators) error {
	var errs error
	for _, p := range cfg.Service.Pipelines {
		for _, id := range p.Receivers {
			if _, ok := cfg.Receivers[id]; ok {
				continue
			}
			if _, ok := cfg.Connectors[id]; ok {
				continue
			}
			translator, ok := translators.Connectors.Get(id)
			if !ok {
				continue
			}
			connCfg, err := translator.Translate(conf)
			if err != nil {
				errs = multierr.Append(errs, err)
				continue
			}
			cfg.Connectors[id] = connCfg
		}
		for _, id := range p.Exporters {
			if _, ok := cfg.Exporters[id]; ok {
				continue
			}
			if _, ok := cfg.Connectors[id]; ok {
				continue
			}
			translator, ok := translators.Connectors.Get(id)
			if !ok {
				continue
			}
			connCfg, err := translator.Translate(conf)
			if err != nil {
				errs = multierr.Append(errs, err)
				continue
			}
			cfg.Connectors[id] = connCfg
		}
	}
	return errs
}

// buildComponents attempts to translate a component for each ID in the set.
// IDs that exist in connectors are skipped since they are handled separately.
func buildComponents[C component.Config, ID common.TranslatorID](
	conf *confmap.Conf,
	ids []ID,
	components map[ID]C,
	getTranslator func(ID) (common.Translator[C, ID], bool),
	connectors ...map[component.ID]component.Config,
) error {
	var errs error
	for _, id := range ids {
		if len(connectors) > 0 && connectors[0] != nil {
			if cID, ok := any(id).(component.ID); ok {
				if _, isConnector := connectors[0][cID]; isConnector {
					continue
				}
			}
		}
		translator, ok := getTranslator(id)
		if !ok {
			errs = multierr.Append(errs, fmt.Errorf("missing translator for %v", id.Name()))
			continue
		}
		cfg, err := translator.Translate(conf)
		if err != nil {
			errs = multierr.Append(errs, err)
			continue
		}
		components[id] = cfg
	}
	return errs
}
