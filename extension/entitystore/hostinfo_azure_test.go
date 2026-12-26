// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package entitystore

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	azuremeta "github.com/open-telemetry/opentelemetry-collector-contrib/processor/resourcedetectionprocessor/metadataproviders/azure"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

type fakeImageSource struct {
	value string
	err   error
}

func (f fakeImageSource) image(context.Context) (string, error) { return f.value, f.err }

func azureMD(name, computerName string) *azuremeta.ComputeMetadata {
	md := &azuremeta.ComputeMetadata{VMID: "vm-1", Name: name, VMSize: "Standard_D2ds_v6"}
	md.OSProfile.ComputerName = computerName
	return md
}

// On AKS compute.name is the scale set instance name and only the computer name
// matches the Kubernetes node name.
func TestAzureFetcher_HostnameIsComputerName(t *testing.T) {
	f, err := azureFetcher(&fakeAzureProvider{md: azureMD("aks-nodepool1-123-vmss_0", "aks-nodepool1-123-vmss000000")}, nil, zap.NewNop())(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "aks-nodepool1-123-vmss000000", f.hostname)
}

func TestAzureFetcher_HostnameFallsBackToName(t *testing.T) {
	f, err := azureFetcher(&fakeAzureProvider{md: azureMD("vm-name", "")}, nil, zap.NewNop())(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "vm-name", f.hostname)
}

func TestAzureFetcher_ImageFromSource(t *testing.T) {
	f, err := azureFetcher(&fakeAzureProvider{md: azureMD("n", "n")}, fakeImageSource{value: "img-1"}, zap.NewNop())(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "img-1", f.imageID)
}

func TestAzureFetcher_ImageFailureIsNotFatal(t *testing.T) {
	f, err := azureFetcher(&fakeAzureProvider{md: azureMD("n", "n")}, fakeImageSource{err: errors.New("boom")}, zap.NewNop())(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "vm-1", f.instanceID)
	assert.Empty(t, f.imageID)
}

func TestAzureIncomplete(t *testing.T) {
	assert.True(t, azureIncomplete(hostFields{instanceType: "t"}))
	assert.False(t, azureIncomplete(hostFields{imageID: "i"}))
}

func imdsServer(t *testing.T, code int, body string, gotHeader *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotHeader != nil {
			*gotHeader = r.Header.Get("Metadata")
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestIMDSImage(t *testing.T) {
	// The document also holds an osProfile with account details that must be ignored.
	osProfile := `"osProfile":{"adminUsername":"azureuser","computerName":"c"},`
	tests := []struct {
		name string
		body string
		want string
	}{
		{
			name: "gallery image (AKS) keeps its resource ID",
			body: `{` + osProfile + `"version":"202612.10.0","storageProfile":{"imageReference":{"id":"/subscriptions/s/resourceGroups/AKS-Ubuntu/providers/Microsoft.Compute/galleries/AKSUbuntu/images/2404gen2containerd/versions/202612.10.0","publisher":"","offer":"","sku":"","version":""}}}`,
			want: "/subscriptions/s/resourceGroups/AKS-Ubuntu/providers/Microsoft.Compute/galleries/AKSUbuntu/images/2404gen2containerd/versions/202612.10.0",
		},
		{
			name: "marketplace image uses the resolved version",
			body: `{` + osProfile + `"version":"22.04.202612120","storageProfile":{"imageReference":{"id":"","publisher":"Canonical","offer":"0001-com-ubuntu-server-jammy","sku":"22_04-lts-gen2","version":"latest"}}}`,
			want: "Canonical:0001-com-ubuntu-server-jammy:22_04-lts-gen2:22.04.202612120",
		},
		{
			name: "marketplace image with a pinned version",
			body: `{"version":"","storageProfile":{"imageReference":{"publisher":"p","offer":"o","sku":"s","version":"1.2.3"}}}`,
			want: "p:o:s:1.2.3",
		},
		{
			name: "latest that was never resolved is not reported",
			body: `{"version":"latest","storageProfile":{"imageReference":{"publisher":"p","offer":"o","sku":"s","version":"latest"}}}`,
			want: "",
		},
		{
			name: "specialized disk has no image",
			body: `{"version":"","storageProfile":{"imageReference":{"id":"","publisher":"","offer":"","sku":"","version":""}}}`,
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var header string
			srv := imdsServer(t, http.StatusOK, tt.body, &header)
			got, err := newAzureImageSource(srv.URL).image(context.Background())
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, "true", header, "IMDS requires the Metadata header")
		})
	}
}

func TestIMDSImage_Errors(t *testing.T) {
	srv := imdsServer(t, http.StatusInternalServerError, "oops", nil)
	_, err := newAzureImageSource(srv.URL).image(context.Background())
	assert.ErrorContains(t, err, "HTTP 500")

	srv = imdsServer(t, http.StatusOK, "not json", nil)
	_, err = newAzureImageSource(srv.URL).image(context.Background())
	assert.Error(t, err)
}

// Only the machine type may come from a label on AKS: the zone label is the fault
// domain ("0") where IMDS reports no zone, and the name and image labels differ
// from, or are not, the IMDS values.
func TestNodeLabelHostInfo_AzureKeysOnlyFillType(t *testing.T) {
	labels := map[string]string{
		"node.kubernetes.io/instance-type":        "Standard_D2ds_v6",
		"topology.kubernetes.io/zone":             "0",
		"kubernetes.io/hostname":                  "aks-nodepool1-123-vmss000000",
		"kubernetes.azure.com/node-image-version": "AKSUbuntu-2404gen2containerd-202612.10.0",
	}
	h := newLabelInfo(hostFields{}, gkeNode(labels))
	h.keys = azureNodeLabelKeys
	assert.Equal(t, "Standard_D2ds_v6", h.GetInstanceType())
	assert.Empty(t, h.GetAvailabilityZone(), "no zone fallback on Azure")
	assert.Empty(t, h.GetHostname())
	assert.Empty(t, h.GetImageID())
	assert.Empty(t, h.GetInstanceID())
}
