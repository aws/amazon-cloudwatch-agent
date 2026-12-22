// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package entitystore

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/compute/metadata"
	azuremeta "github.com/open-telemetry/opentelemetry-collector-contrib/processor/resourcedetectionprocessor/metadataproviders/azure"
	"go.uber.org/zap"
)

const (
	hostInfoFetchTimeout    = 3 * time.Second
	hostInfoRetryInitial    = 1 * time.Second
	hostInfoRetryMax        = 30 * time.Second
	gceInstanceIDPath       = "instance/id"
	gceHostnamePath         = "instance/hostname"
	gceZonePath             = "instance/zone"
	gceMachineTypePath      = "instance/machine-type"
	gceImagePath            = "instance/image"
	hostInfoFetchLogMessage = "Failed to fetch host metadata, will retry"
)

var errMissingInstanceID = errors.New("instance metadata has no instance ID")

// HostInfo is the node metadata the LeaseWriter publishes. EC2Info implements it
// for AWS; cloudHostInfo implements it for Azure and GCP.
type HostInfo interface {
	GetInstanceID() string
	GetHostname() string
	GetInstanceType() string
	GetImageID() string
	GetAvailabilityZone() string
}

var _ HostInfo = (*EC2Info)(nil)

// hostFields are the attributes resolved from a cloud's instance metadata service.
type hostFields struct {
	instanceID       string
	hostname         string
	instanceType     string
	imageID          string
	availabilityZone string
}

// cloudHostInfo is a HostInfo filled in the background from a cloud's instance
// metadata service. Until the instance ID is known every getter returns "".
type cloudHostInfo struct {
	mu     sync.RWMutex
	fields hostFields
}

var _ HostInfo = (*cloudHostInfo)(nil)

func (c *cloudHostInfo) set(f hostFields) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fields = f
}

func (c *cloudHostInfo) GetInstanceID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.fields.instanceID
}

func (c *cloudHostInfo) GetHostname() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.fields.hostname
}

func (c *cloudHostInfo) GetInstanceType() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.fields.instanceType
}

func (c *cloudHostInfo) GetImageID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.fields.imageID
}

func (c *cloudHostInfo) GetAvailabilityZone() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.fields.availabilityZone
}

// startCloudHostInfo resolves host metadata with fetch in a goroutine, retrying
// with backoff until it returns an instance ID or done is closed.
func startCloudHostInfo(fetch func(context.Context) (hostFields, error), done <-chan struct{}, logger *zap.Logger) *cloudHostInfo {
	info := &cloudHostInfo{}
	go func() {
		backoff := hostInfoRetryInitial
		for {
			ctx, cancel := context.WithTimeout(context.Background(), hostInfoFetchTimeout)
			fields, err := fetch(ctx)
			cancel()
			if err == nil {
				info.set(fields)
				return
			}
			logger.Debug(hostInfoFetchLogMessage, zap.Error(err), zap.Duration("backoff", backoff))
			select {
			case <-done:
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, hostInfoRetryMax)
		}
	}()
	return info
}

// azureComputeProvider is the part of the contrib Azure IMDS provider used here.
type azureComputeProvider interface {
	Metadata(ctx context.Context) (*azuremeta.ComputeMetadata, error)
}

// newAzureHostInfo and newGCEHostInfo are vars so tests can stub the metadata services.
var newAzureHostInfo = func(done <-chan struct{}, logger *zap.Logger) HostInfo {
	return startCloudHostInfo(azureFetcher(azuremeta.NewProvider()), done, logger)
}

// azureFetcher reads the VM's compute document from Azure IMDS. IMDS reports no
// image ID for the VM, so it stays empty.
func azureFetcher(p azureComputeProvider) func(context.Context) (hostFields, error) {
	return func(ctx context.Context) (hostFields, error) {
		md, err := p.Metadata(ctx)
		if err != nil {
			return hostFields{}, err
		}
		if md.VMID == "" {
			return hostFields{}, errMissingInstanceID
		}
		return hostFields{
			instanceID:       md.VMID,
			hostname:         md.Name,
			instanceType:     md.VMSize,
			availabilityZone: md.AvailabilityZone,
		}, nil
	}
}

// gceMetadataClient is the part of the GCE metadata client used here.
type gceMetadataClient interface {
	GetWithContext(ctx context.Context, suffix string) (string, error)
}

var newGCEHostInfo = func(done <-chan struct{}, logger *zap.Logger) HostInfo {
	return startCloudHostInfo(gceFetcher(metadata.NewClient(nil), logger), done, logger)
}

// gceFetcher reads the instance's attributes from the GCE metadata server. Only
// the instance ID is required. On GKE with Workload Identity the metadata server
// does not serve every path, so a failing optional path leaves that attribute empty.
func gceFetcher(c gceMetadataClient, logger *zap.Logger) func(context.Context) (hostFields, error) {
	return func(ctx context.Context) (hostFields, error) {
		id, err := c.GetWithContext(ctx, gceInstanceIDPath)
		if err != nil {
			return hostFields{}, err
		}
		if id == "" {
			return hostFields{}, errMissingInstanceID
		}
		optional := func(path string) string {
			v, err := c.GetWithContext(ctx, path)
			if err != nil {
				logger.Debug("Optional GCE metadata path unavailable", zap.String("path", path), zap.Error(err))
				return ""
			}
			return v
		}
		return hostFields{
			instanceID:       id,
			hostname:         optional(gceHostnamePath),
			instanceType:     lastPathSegment(optional(gceMachineTypePath)),
			imageID:          lastPathSegment(optional(gceImagePath)),
			availabilityZone: lastPathSegment(optional(gceZonePath)),
		}, nil
	}
}

// lastPathSegment turns "projects/123/zones/us-central1-a" into "us-central1-a".
func lastPathSegment(v string) string {
	if i := strings.LastIndex(v, "/"); i >= 0 {
		return v[i+1:]
	}
	return v
}
