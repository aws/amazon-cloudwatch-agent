// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package droporiginalpayload

import (
	"context"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/pdata/pprofile"
	"go.opentelemetry.io/collector/pdata/pprofile/pprofileotlp"
	"go.opentelemetry.io/collector/processor/processortest"
	"go.opentelemetry.io/collector/processor/xprocessor"
)

type originalPayload struct {
	payload, format bool
}

func TestProcessProfiles(t *testing.T) {
	both := originalPayload{payload: true, format: true}
	testCases := map[string][]originalPayload{
		"WithPayload":    {both},
		"WithoutPayload": {{}},
		"PayloadOnly":    {{payload: true}},
		"FormatOnly":     {{format: true}},
		"Mixed":          {both, {}, both},
		"Empty":          {},
	}
	for name, input := range testCases {
		t.Run(name, func(t *testing.T) {
			want := newProfiles(make([]originalPayload, len(input)))
			got := process(t, newProfiles(input))
			assert.Equal(t, marshal(t, want), marshal(t, got))
		})
	}
}

func TestProcessProfiles_AcrossResourcesAndScopes(t *testing.T) {
	pd := pprofile.NewProfiles()
	for range 2 {
		rp := pd.ResourceProfiles().AppendEmpty()
		for range 2 {
			setOriginalPayload(rp.ScopeProfiles().AppendEmpty().Profiles().AppendEmpty(), originalPayload{payload: true, format: true})
		}
	}

	got := process(t, pd)

	count := 0
	for _, rp := range got.ResourceProfiles().All() {
		for _, sp := range rp.ScopeProfiles().All() {
			for _, profile := range sp.Profiles().All() {
				count++
				assert.Zero(t, profile.OriginalPayload().Len())
				assert.Empty(t, profile.OriginalPayloadFormat())
			}
		}
	}
	assert.Equal(t, 4, count)
}

func TestProcessProfiles_ReleasesPayload(t *testing.T) {
	const size = 16 << 20
	pd := newProfiles(nil)
	pd.ResourceProfiles().At(0).ScopeProfiles().At(0).Profiles().AppendEmpty().OriginalPayload().FromRaw(make([]byte, size))

	got := process(t, pd)

	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	assert.Less(t, m.HeapAlloc, uint64(size/2))
	runtime.KeepAlive(got)
}

func process(t *testing.T, pd pprofile.Profiles) pprofile.Profiles {
	t.Helper()
	factory := NewFactory()
	sink := new(consumertest.ProfilesSink)
	profilesProcessor, err := factory.(xprocessor.Factory).CreateProfiles(context.Background(), processortest.NewNopSettings(factory.Type()), factory.CreateDefaultConfig(), sink)
	require.NoError(t, err)
	require.NoError(t, profilesProcessor.ConsumeProfiles(context.Background(), pd))
	require.Len(t, sink.AllProfiles(), 1)
	return sink.AllProfiles()[0]
}

func newProfiles(input []originalPayload) pprofile.Profiles {
	pd := pprofile.NewProfiles()
	dictionary := pd.Dictionary()
	dictionary.StringTable().Append("", "samples", "count", "thread.name")
	attribute := dictionary.AttributeTable().AppendEmpty()
	attribute.SetKeyStrindex(3)
	attribute.Value().SetStr("main")

	rp := pd.ResourceProfiles().AppendEmpty()
	rp.Resource().Attributes().PutStr("service.name", "test-service")
	sp := rp.ScopeProfiles().AppendEmpty()
	sp.Scope().SetName("test-scope")
	for i, op := range input {
		profile := sp.Profiles().AppendEmpty()
		profile.SetProfileID(pprofile.ProfileID([16]byte{byte(i + 1)}))
		profile.SampleType().SetTypeStrindex(1)
		profile.SampleType().SetUnitStrindex(2)
		profile.SetDurationNano(uint64(i + 1))
		profile.AttributeIndices().Append(0)
		profile.Samples().AppendEmpty().Values().Append(int64(i + 1))
		setOriginalPayload(profile, op)
	}
	return pd
}

func setOriginalPayload(profile pprofile.Profile, op originalPayload) {
	if op.payload {
		profile.OriginalPayload().FromRaw([]byte("payload"))
	}
	if op.format {
		profile.SetOriginalPayloadFormat("jfr")
	}
}

func marshal(t *testing.T, pd pprofile.Profiles) []byte {
	t.Helper()
	data, err := pprofileotlp.NewExportRequestFromProfiles(pd).MarshalProto()
	require.NoError(t, err)
	return data
}
