// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package entitystore

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	azuremeta "github.com/open-telemetry/opentelemetry-collector-contrib/processor/resourcedetectionprocessor/metadataproviders/azure"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type fakeAzureProvider struct {
	md  *azuremeta.ComputeMetadata
	err error
}

func (f *fakeAzureProvider) Metadata(context.Context) (*azuremeta.ComputeMetadata, error) {
	return f.md, f.err
}

type fakeGCEClient struct {
	values map[string]string
}

func (f *fakeGCEClient) GetWithContext(_ context.Context, suffix string) (string, error) {
	if v, ok := f.values[suffix]; ok {
		return v, nil
	}
	return "", errors.New("not found: " + suffix)
}

func TestAzureFetcher(t *testing.T) {
	fields, err := azureFetcher(&fakeAzureProvider{md: &azuremeta.ComputeMetadata{
		VMID:             "vm-id-1",
		Name:             "aks-nodepool1-vmss000000",
		VMSize:           "Standard_NC4as_T4_v3",
		AvailabilityZone: "2",
	}}, nil, zap.NewNop())(context.Background())
	require.NoError(t, err)
	assert.Equal(t, hostFields{
		instanceID:       "vm-id-1",
		hostname:         "aks-nodepool1-vmss000000",
		instanceType:     "Standard_NC4as_T4_v3",
		availabilityZone: "2",
	}, fields)
}

func TestAzureFetcher_Errors(t *testing.T) {
	_, err := azureFetcher(&fakeAzureProvider{err: errors.New("imds down")}, nil, zap.NewNop())(context.Background())
	assert.Error(t, err)

	_, err = azureFetcher(&fakeAzureProvider{md: &azuremeta.ComputeMetadata{Name: "no-id"}}, nil, zap.NewNop())(context.Background())
	assert.ErrorIs(t, err, errMissingInstanceID)
}

func TestGCEFetcher(t *testing.T) {
	c := &fakeGCEClient{values: map[string]string{
		"instance/id":           "1234567890",
		"instance/hostname":     "gke-node.c.proj.internal",
		"instance/machine-type": "projects/123/machineTypes/n1-standard-4",
		"instance/zone":         "projects/123/zones/us-central1-a",
		"instance/image":        "projects/cos-cloud/global/images/cos-117",
	}}
	fields, err := gceFetcher(c, nil, zap.NewNop())(context.Background())
	require.NoError(t, err)
	assert.Equal(t, hostFields{
		instanceID:       "1234567890",
		hostname:         "gke-node.c.proj.internal",
		instanceType:     "n1-standard-4",
		imageID:          "cos-117",
		availabilityZone: "us-central1-a",
	}, fields)
}

func TestGCEFetcher_OptionalPathsMayFail(t *testing.T) {
	// Workload Identity: the instance ID is served, hostname and machine type are not.
	c := &fakeGCEClient{values: map[string]string{
		"instance/id":   "42",
		"instance/zone": "projects/1/zones/europe-west1-b",
	}}
	fields, err := gceFetcher(c, nil, zap.NewNop())(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "42", fields.instanceID)
	assert.Equal(t, "europe-west1-b", fields.availabilityZone)
	assert.Empty(t, fields.hostname)
	assert.Empty(t, fields.instanceType)
}

func TestGCEFetcher_InstanceIDRequired(t *testing.T) {
	_, err := gceFetcher(&fakeGCEClient{values: map[string]string{}}, nil, zap.NewNop())(context.Background())
	assert.Error(t, err)
}

func TestLastPathSegment(t *testing.T) {
	assert.Equal(t, "us-central1-a", lastPathSegment("projects/123/zones/us-central1-a"))
	assert.Equal(t, "plain", lastPathSegment("plain"))
	assert.Empty(t, lastPathSegment(""))
}

func TestStartCloudHostInfo_RetriesUntilSuccess(t *testing.T) {
	var calls atomic.Int32
	fetch := func(context.Context) (hostFields, error) {
		if calls.Add(1) < 2 {
			return hostFields{}, errors.New("not yet")
		}
		return hostFields{instanceID: "i-1", instanceType: "type-1"}, nil
	}
	done := make(chan struct{})
	defer close(done)

	info := startCloudHostInfo(fetch, nil, 0, done, zap.NewNop())
	assert.Empty(t, info.GetInstanceID(), "empty until the first successful fetch")

	require.Eventually(t, func() bool { return info.GetInstanceID() == "i-1" }, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, "type-1", info.GetInstanceType())
	assert.Empty(t, info.GetHostname())
	assert.Empty(t, info.GetImageID())
	assert.Empty(t, info.GetAvailabilityZone())
}

func TestStartCloudHostInfo_StopsOnDone(t *testing.T) {
	var calls atomic.Int32
	fetch := func(context.Context) (hostFields, error) {
		calls.Add(1)
		return hostFields{}, errors.New("always failing")
	}
	done := make(chan struct{})
	info := startCloudHostInfo(fetch, nil, 0, done, zap.NewNop())
	require.Eventually(t, func() bool { return calls.Load() >= 1 }, 2*time.Second, 10*time.Millisecond)
	close(done)

	time.Sleep(100 * time.Millisecond)
	n := calls.Load()
	time.Sleep(1500 * time.Millisecond)
	assert.Equal(t, n, calls.Load(), "no further fetches after done is closed")
	assert.Empty(t, info.GetInstanceID())
}
