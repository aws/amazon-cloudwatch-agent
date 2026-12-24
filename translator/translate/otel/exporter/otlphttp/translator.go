// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package otlphttp

import (
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/config/configauth"
	"go.opentelemetry.io/collector/config/configcompression"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/exporter"
	"go.opentelemetry.io/collector/exporter/exporterhelper"
	"go.opentelemetry.io/collector/exporter/otlphttpexporter"

	"github.com/aws/amazon-cloudwatch-agent/translator/translate/otel/common"
)

// EndpointConfig specifies signal-specific endpoints for the otlphttp exporter.
type EndpointConfig struct {
	LogsEndpoint     string
	MetricsEndpoint  string
	TracesEndpoint   string
	ProfilesEndpoint string
}

// gzipCompressionLevel is below the stdlib default (6): on OTLP export requests
// level 4 used 0.63-0.88x the gzip CPU of level 6 for 3-8% more compressed bytes.
const gzipCompressionLevel configcompression.Level = 4

type translator struct {
	name             string
	factory          exporter.Factory
	endpoint         EndpointConfig
	authenticator    component.ID
	requestQueueSize *int64
}

type Option func(*translator)

// WithAuthenticator sets a custom authenticator extension for the exporter.
func WithAuthenticator(id component.ID) Option {
	return func(t *translator) {
		t.authenticator = id
	}
}

// WithRequestQueueSize emits an explicit non-blocking sending_queue capping the
// exporter to size requests.
func WithRequestQueueSize(size int64) Option {
	return func(t *translator) {
		t.requestQueueSize = &size
	}
}

var _ common.ComponentTranslator = (*translator)(nil)

// NewTranslatorWithName creates an otlphttp exporter translator with the given
// endpoint configuration.
func NewTranslatorWithName(name string, endpoint EndpointConfig, opts ...Option) common.ComponentTranslator {
	t := &translator{
		name:     name,
		factory:  otlphttpexporter.NewFactory(),
		endpoint: endpoint,
	}
	for _, opt := range opts {
		opt(t)
	}
	return t
}

func (t *translator) ID() component.ID {
	return component.NewIDWithName(t.factory.Type(), t.name)
}

func (t *translator) Translate(_ *confmap.Conf) (component.Config, error) {
	cfg := t.factory.CreateDefaultConfig().(*otlphttpexporter.Config)

	if t.endpoint.LogsEndpoint != "" {
		cfg.LogsEndpoint = t.endpoint.LogsEndpoint
	}
	if t.endpoint.MetricsEndpoint != "" {
		cfg.MetricsEndpoint = t.endpoint.MetricsEndpoint
	}
	if t.endpoint.TracesEndpoint != "" {
		cfg.TracesEndpoint = t.endpoint.TracesEndpoint
	}
	if t.endpoint.ProfilesEndpoint != "" {
		cfg.ProfilesEndpoint = t.endpoint.ProfilesEndpoint
	}
	cfg.ClientConfig.Compression = configcompression.TypeGzip
	cfg.ClientConfig.CompressionParams = configcompression.CompressionParams{Level: gzipCompressionLevel}
	if t.authenticator.Type().String() != "" {
		cfg.ClientConfig.Auth = configoptional.Some(configauth.Config{
			AuthenticatorID: t.authenticator,
		})
	}

	// Disable the exporter batcher; CWA batches in the pipeline batchprocessor.
	//
	// Use the OUTER Optional. Inner Batch=None writes "batch: null" in YAML
	// which the collector's confmap round-trip promotes back to Some(defaults),
	// re-enabling the batcher.
	cfg.QueueConfig = configoptional.None[exporterhelper.QueueBatchConfig]()

	// A cap needs an explicit queue: None serializes as absent and the collector
	// replaces it with its own default.
	if t.requestQueueSize != nil {
		queueConfig := exporterhelper.NewDefaultQueueConfig()
		queueConfig.QueueSize = *t.requestQueueSize
		cfg.QueueConfig = configoptional.Some(queueConfig)
	}

	return cfg, nil
}
