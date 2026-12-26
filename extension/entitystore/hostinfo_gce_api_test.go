// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package entitystore

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const (
	testInstancePath = "/projects/p/zones/us-central1-a/instances/node-1"
	testDiskPath     = "/projects/p/zones/us-central1-a/disks/node-1"
)

// computeServer fakes the two Compute API calls. instanceCode and diskCode set the
// HTTP status of each; calls counts the requests it served.
func computeServer(t *testing.T, instanceCode, diskCode int, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var base string
	mux.HandleFunc(testInstancePath, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		if instanceCode != http.StatusOK {
			w.WriteHeader(instanceCode)
			return
		}
		_, _ = w.Write([]byte(`{"machineType":"https://www.googleapis.com/compute/v1/projects/p/zones/us-central1-a/machineTypes/e2-medium",` +
			`"disks":[{"boot":false,"source":"` + base + `/projects/p/zones/us-central1-a/disks/data"},` +
			`{"boot":true,"source":"` + base + testDiskPath + `"}]}`))
	})
	mux.HandleFunc(testDiskPath, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		if diskCode != http.StatusOK {
			w.WriteHeader(diskCode)
			return
		}
		_, _ = w.Write([]byte(`{"sourceImage":"https://www.googleapis.com/compute/v1/projects/gke-node-images/global/images/gke-1366-cos"}`))
	})
	srv := httptest.NewServer(mux)
	base = srv.URL
	t.Cleanup(srv.Close)
	return srv
}

func testAPI(srv *httptest.Server) computeAPI {
	return &httpComputeAPI{baseURL: srv.URL, client: srv.Client()}
}

func TestComputeAPILookup(t *testing.T) {
	var calls atomic.Int32
	api := testAPI(computeServer(t, http.StatusOK, http.StatusOK, &calls))
	mt, img, err := api.lookup(context.Background(), "p", "us-central1-a", "node-1")
	require.NoError(t, err)
	assert.Equal(t, "e2-medium", lastPathSegment(mt))
	assert.Equal(t, "gke-1366-cos", lastPathSegment(img))
	assert.EqualValues(t, 2, calls.Load(), "one instances.get and one disks.get, for the boot disk only")
}

func TestComputeAPILookup_Forbidden(t *testing.T) {
	var calls atomic.Int32
	api := testAPI(computeServer(t, http.StatusForbidden, http.StatusOK, &calls))
	mt, img, err := api.lookup(context.Background(), "p", "us-central1-a", "node-1")
	require.ErrorContains(t, err, "HTTP 403")
	assert.Empty(t, mt)
	assert.Empty(t, img)
	assert.EqualValues(t, 1, calls.Load(), "no disk call after the instance call failed")
}

func TestComputeAPILookup_DiskFailureKeepsMachineType(t *testing.T) {
	var calls atomic.Int32
	api := testAPI(computeServer(t, http.StatusOK, http.StatusForbidden, &calls))
	mt, img, err := api.lookup(context.Background(), "p", "us-central1-a", "node-1")
	require.ErrorContains(t, err, "HTTP 403")
	assert.Equal(t, "e2-medium", lastPathSegment(mt))
	assert.Empty(t, img)
}

func TestComputeAPILookup_MissingIdentifiers(t *testing.T) {
	api := &httpComputeAPI{baseURL: "http://unused"}
	for _, args := range [][3]string{{"", "z", "n"}, {"p", "", "n"}, {"p", "z", ""}} {
		_, _, err := api.lookup(context.Background(), args[0], args[1], args[2])
		assert.Error(t, err, "%v", args)
	}
}

type fakeComputeAPI struct {
	machineType, image string
	err                error
	calls              atomic.Int32
}

func (f *fakeComputeAPI) lookup(context.Context, string, string, string) (string, string, error) {
	f.calls.Add(1)
	return f.machineType, f.image, f.err
}

func gceValues(extra map[string]string) *fakeGCEClient {
	v := map[string]string{
		gceInstanceIDPath: "123",
		gceZonePath:       "projects/1/zones/us-central1-a",
		gceHostnamePath:   "node-1.internal",
		gceProjectIDPath:  "p",
		gceNamePath:       "node-1",
	}
	for k, val := range extra {
		v[k] = val
	}
	return &fakeGCEClient{values: v}
}

func TestGCEFetcher_ComputeAPIFillsWhatMetadataLacks(t *testing.T) {
	api := &fakeComputeAPI{machineType: "zones/z/machineTypes/e2-medium", image: "global/images/img-1"}
	f, err := gceFetcher(gceValues(nil), api, zap.NewNop())(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "e2-medium", f.instanceType)
	assert.Equal(t, "img-1", f.imageID)
	assert.Equal(t, "123", f.instanceID)
}

func TestGCEFetcher_MetadataValuesWinAndSkipTheAPI(t *testing.T) {
	api := &fakeComputeAPI{machineType: "other", image: "other"}
	c := gceValues(map[string]string{gceMachineTypePath: "projects/1/machineTypes/n2-standard-4", gceImagePath: "projects/x/global/images/img-0"})
	f, err := gceFetcher(c, api, zap.NewNop())(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "n2-standard-4", f.instanceType)
	assert.Equal(t, "img-0", f.imageID)
	assert.Zero(t, api.calls.Load(), "the Compute API is not called when the metadata server has both")
}

func TestGCEFetcher_ComputeAPIFailureIsNotFatal(t *testing.T) {
	api := &fakeComputeAPI{err: errors.New("HTTP 403")}
	f, err := gceFetcher(gceValues(nil), api, zap.NewNop())(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "123", f.instanceID)
	assert.Empty(t, f.instanceType)
	assert.Empty(t, f.imageID)
}

func TestGCEIncomplete(t *testing.T) {
	assert.True(t, gceIncomplete(hostFields{instanceType: "t"}))
	assert.True(t, gceIncomplete(hostFields{imageID: "i"}))
	assert.False(t, gceIncomplete(hostFields{instanceType: "t", imageID: "i"}))
}

func TestStartCloudHostInfo_RefreshesUntilComplete(t *testing.T) {
	var n atomic.Int32
	fetch := func(context.Context) (hostFields, error) {
		if n.Add(1) < 3 {
			return hostFields{instanceID: "1"}, nil // first fetches lack the machine type, as before a grant propagates
		}
		return hostFields{instanceID: "1", instanceType: "e2-medium", imageID: "img"}, nil
	}
	done := make(chan struct{})
	defer close(done)
	info := startCloudHostInfo(fetch, gceIncomplete, 10*time.Millisecond, done, zap.NewNop())
	require.Eventually(t, func() bool { return info.GetInstanceType() == "e2-medium" }, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, "img", info.GetImageID())
	assert.Equal(t, "1", info.GetInstanceID())
	settled := n.Load()
	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, settled, n.Load(), "refetching stops once nothing is missing")
}

func TestStartCloudHostInfo_RefreshKeepsKnownValues(t *testing.T) {
	var n atomic.Int32
	fetch := func(context.Context) (hostFields, error) {
		if n.Add(1) == 1 {
			return hostFields{instanceID: "1", instanceType: "e2-medium"}, nil
		}
		return hostFields{instanceID: "1"}, nil // a later fetch that finds less must not erase it
	}
	done := make(chan struct{})
	defer close(done)
	info := startCloudHostInfo(fetch, gceIncomplete, 5*time.Millisecond, done, zap.NewNop())
	require.Eventually(t, func() bool { return n.Load() >= 3 }, 2*time.Second, 5*time.Millisecond)
	assert.Equal(t, "e2-medium", info.GetInstanceType())
}
