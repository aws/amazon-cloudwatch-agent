// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package mapstructure

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/exporter/exporterhelper"
)

type TestConfig struct {
	Boolean   *bool              `mapstructure:"boolean"`
	Struct    *Struct            `mapstructure:"struct"`
	MapStruct map[string]*Struct `mapstructure:"map_struct"`
}

func (t TestConfig) Marshal(conf *confmap.Conf) error {
	if t.Boolean != nil && !*t.Boolean {
		return errors.New("unable to marshal")
	}
	if err := conf.Marshal(t); err != nil {
		return err
	}
	return conf.Merge(confmap.NewFromStringMap(map[string]any{
		"additional": "field",
	}))
}

type Struct struct {
	Name string
}

type TestIDConfig struct {
	Boolean bool              `mapstructure:"bool"`
	Map     map[TestID]string `mapstructure:"map"`
}

func TestMarshal(t *testing.T) {
	cfg := &TestIDConfig{
		Boolean: true,
		Map: map[TestID]string{
			"string": "this is a string",
		},
	}
	got, err := Marshal(cfg)
	assert.NoError(t, err)
	conf := confmap.NewFromStringMap(got)
	assert.Equal(t, true, conf.Get("bool"))
	assert.Equal(t, map[string]any{"string_": "this is a string"}, conf.Get("map"))
}

func TestMarshalDuplicateID(t *testing.T) {
	cfg := &TestIDConfig{
		Boolean: true,
		Map: map[TestID]string{
			"string":  "this is a string",
			"string_": "this is another string",
		},
	}
	_, err := Marshal(cfg)
	assert.Error(t, err)
}

func TestMarshalError(t *testing.T) {
	_, err := Marshal(nil)
	assert.Error(t, err)
}

func TestMarshaler(t *testing.T) {
	cfg := &TestConfig{
		Struct: &Struct{
			Name: "StructName",
		},
	}
	got, err := Marshal(cfg)
	assert.NoError(t, err)
	conf := confmap.NewFromStringMap(got)
	assert.Equal(t, "field", conf.Get("additional"))

	type NestedMarshaler struct {
		TestConfig *TestConfig
	}
	nmCfg := &NestedMarshaler{
		TestConfig: cfg,
	}
	got, err = Marshal(nmCfg)
	assert.NoError(t, err)
	conf = confmap.NewFromStringMap(got)
	sub, err := conf.Sub("testconfig")
	assert.NoError(t, err)
	assert.True(t, sub.IsSet("additional"))
	assert.Equal(t, "field", sub.Get("additional"))
	varBool := false
	nmCfg.TestConfig.Boolean = &varBool
	assert.Error(t, conf.Marshal(nmCfg))
}

type testQueueConfig struct {
	Queue configoptional.Optional[exporterhelper.QueueBatchConfig] `mapstructure:"sending_queue"`
}

func TestMarshalSendingQueue(t *testing.T) {
	batch := exporterhelper.NewDefaultBatchConfig()
	batch.Sizer = exporterhelper.RequestSizerTypeBytes
	batch.MinSize = 0
	batch.MaxSize = 614400
	queue := exporterhelper.NewDefaultQueueConfig()
	queue.Batch = configoptional.Some(batch)

	got, err := Marshal(&testQueueConfig{Queue: configoptional.Some(queue)})
	require.NoError(t, err)
	q, ok := got["sending_queue"].(map[string]any)
	require.True(t, ok, "sending_queue should encode as a map: %v", got)
	assert.Equal(t, "requests", q["sizer"])
	b, ok := q["batch"].(map[string]any)
	require.True(t, ok, "batch should encode as a map: %v", q)
	assert.Equal(t, "bytes", b["sizer"])
	assert.EqualValues(t, 0, b["min_size"])
	assert.EqualValues(t, 614400, b["max_size"])

	// The default batch is unset, so it encodes as absent.
	got, err = Marshal(&testQueueConfig{Queue: configoptional.Some(exporterhelper.NewDefaultQueueConfig())})
	require.NoError(t, err)
	_, hasBatch := got["sending_queue"].(map[string]any)["batch"]
	assert.False(t, hasBatch)

	got, err = Marshal(&testQueueConfig{Queue: configoptional.None[exporterhelper.QueueBatchConfig]()})
	require.NoError(t, err)
	_, hasQueue := got["sending_queue"]
	assert.False(t, hasQueue)
}
