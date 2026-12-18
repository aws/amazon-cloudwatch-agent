// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package droporiginalpayload

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/pipeline"
	"go.opentelemetry.io/collector/processor/processortest"
	"go.opentelemetry.io/collector/processor/xprocessor"
)

func TestFactory(t *testing.T) {
	factory := NewFactory()
	assert.Equal(t, "droporiginalpayload", factory.Type().String())
	cfg := factory.CreateDefaultConfig()
	assert.Equal(t, &Config{}, cfg)
	require.NoError(t, componenttest.CheckConfigStruct(cfg))

	set := processortest.NewNopSettings(factory.Type())
	profilesProcessor, err := factory.(xprocessor.Factory).CreateProfiles(context.Background(), set, cfg, consumertest.NewNop())
	require.NoError(t, err)
	assert.True(t, profilesProcessor.Capabilities().MutatesData)

	_, err = factory.CreateMetrics(context.Background(), set, cfg, consumertest.NewNop())
	assert.ErrorIs(t, err, pipeline.ErrSignalNotSupported)
	_, err = factory.CreateLogs(context.Background(), set, cfg, consumertest.NewNop())
	assert.ErrorIs(t, err, pipeline.ErrSignalNotSupported)
	_, err = factory.CreateTraces(context.Background(), set, cfg, consumertest.NewNop())
	assert.ErrorIs(t, err, pipeline.ErrSignalNotSupported)
}
