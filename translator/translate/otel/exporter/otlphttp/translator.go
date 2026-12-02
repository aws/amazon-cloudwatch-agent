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

type translator struct {
	name             string
	factory          exporter.Factory
	endpoint         EndpointConfig
	authenticator    component.ID
	requestQueueSize *int64
	maxRequestBytes  int64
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

// WithMaxRequestBytes splits each export request into requests of at most
// maxBytes of uncompressed protobuf, using the exporter's sending_queue
// batcher. min_size 0 makes the batcher split only, never merge, so each
// request keeps the client metadata (for example the log group and stream
// headers) of the pipeline batch it came from.
func WithMaxRequestBytes(maxBytes int64) Option {
	return func(t *translator) {
		t.maxRequestBytes = maxBytes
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

	// A cap or a byte split needs an explicit queue: None serializes as absent
	// and the collector replaces it with its own default.
	if t.requestQueueSize != nil || t.maxRequestBytes > 0 {
		queueConfig := exporterhelper.NewDefaultQueueConfig()
		if t.requestQueueSize != nil {
			queueConfig.QueueSize = *t.requestQueueSize
		}
		if t.maxRequestBytes > 0 {
			batchConfig := exporterhelper.NewDefaultBatchConfig()
			batchConfig.Sizer = exporterhelper.RequestSizerTypeBytes
			batchConfig.MinSize = 0
			batchConfig.MaxSize = t.maxRequestBytes
			queueConfig.Batch = configoptional.Some(batchConfig)
		}
		cfg.QueueConfig = configoptional.Some(queueConfig)
	}

	return cfg, nil
}
