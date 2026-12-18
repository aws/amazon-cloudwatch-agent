// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package droporiginalpayload

import (
	"context"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/consumer/xconsumer"
	"go.opentelemetry.io/collector/processor"
	"go.opentelemetry.io/collector/processor/processorhelper/xprocessorhelper"
	"go.opentelemetry.io/collector/processor/xprocessor"
)

const stability = component.StabilityLevelDevelopment

var (
	TypeStr, _            = component.NewType("droporiginalpayload")
	processorCapabilities = consumer.Capabilities{MutatesData: true}
)

func NewFactory() processor.Factory {
	return xprocessor.NewFactory(
		TypeStr,
		createDefaultConfig,
		xprocessor.WithProfiles(createProfilesProcessor, stability),
	)
}

func createDefaultConfig() component.Config {
	return &Config{}
}

func createProfilesProcessor(
	ctx context.Context,
	set processor.Settings,
	cfg component.Config,
	nextConsumer xconsumer.Profiles,
) (xprocessor.Profiles, error) {
	return xprocessorhelper.NewProfiles(
		ctx,
		set,
		cfg,
		nextConsumer,
		processProfiles,
		xprocessorhelper.WithCapabilities(processorCapabilities),
	)
}
