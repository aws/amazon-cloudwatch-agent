// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package entitystore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/compute/metadata"
	azuremeta "github.com/open-telemetry/opentelemetry-collector-contrib/processor/resourcedetectionprocessor/metadataproviders/azure"
	"go.uber.org/zap"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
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
	gceProjectIDPath        = "project/project-id"
	gceNamePath             = "instance/name"
	computeAPIBaseURL       = "https://compute.googleapis.com/compute/v1"
	hostInfoRefreshInterval = 15 * time.Minute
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

// merge stores the non-empty fields of f over the current ones, so a later fetch
// that finds more attributes fills them in without erasing what is already known.
func (c *cloudHostInfo) merge(f hostFields) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for dst, src := range map[*string]string{
		&c.fields.instanceID:       f.instanceID,
		&c.fields.hostname:         f.hostname,
		&c.fields.instanceType:     f.instanceType,
		&c.fields.imageID:          f.imageID,
		&c.fields.availabilityZone: f.availabilityZone,
	} {
		if src != "" {
			*dst = src
		}
	}
}

func (c *cloudHostInfo) snapshot() hostFields {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.fields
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
// with backoff until it returns an instance ID or done is closed. When incomplete
// reports that an attribute is still missing and may appear later (for example once
// a permission is granted), it keeps refetching every refresh and fills in the gaps.
func startCloudHostInfo(fetch func(context.Context) (hostFields, error), incomplete func(hostFields) bool, refresh time.Duration, done <-chan struct{}, logger *zap.Logger) *cloudHostInfo {
	info := &cloudHostInfo{}
	go func() {
		backoff := hostInfoRetryInitial
		for {
			ctx, cancel := context.WithTimeout(context.Background(), hostInfoFetchTimeout)
			fields, err := fetch(ctx)
			cancel()
			if err == nil {
				info.merge(fields)
				if incomplete == nil || !incomplete(info.snapshot()) {
					return
				}
				backoff = refresh
			} else {
				logger.Debug(hostInfoFetchLogMessage, zap.Error(err), zap.Duration("backoff", backoff))
				if info.GetInstanceID() != "" {
					backoff = refresh
				}
			}
			select {
			case <-done:
				return
			case <-time.After(backoff):
			}
			if info.GetInstanceID() == "" {
				backoff = min(backoff*2, hostInfoRetryMax)
			}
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
	return startCloudHostInfo(azureFetcher(azuremeta.NewProvider()), nil, 0, done, logger)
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
	fetch := gceFetcher(metadata.NewClient(nil), newComputeAPI(computeAPIBaseURL), logger)
	return startCloudHostInfo(fetch, gceIncomplete, hostInfoRefreshInterval, done, logger)
}

// gceIncomplete reports whether the machine type or image could still be found later,
// for example after the agent's service account is granted roles/compute.viewer.
func gceIncomplete(f hostFields) bool {
	return f.instanceType == "" || f.imageID == ""
}

// gceFetcher reads the instance's attributes from the GCE metadata server. Only
// the instance ID is required. On GKE with Workload Identity the metadata server
// does not serve every path (machine type and image return 404), so those two are
// then read from the Compute API when the agent's service account may call it; a
// failing optional path leaves that attribute empty.
func gceFetcher(c gceMetadataClient, api computeAPI, logger *zap.Logger) func(context.Context) (hostFields, error) {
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
		zone := optional(gceZonePath)
		f := hostFields{
			instanceID:       id,
			hostname:         optional(gceHostnamePath),
			instanceType:     lastPathSegment(optional(gceMachineTypePath)),
			imageID:          lastPathSegment(optional(gceImagePath)),
			availabilityZone: lastPathSegment(zone),
		}
		if (f.instanceType == "" || f.imageID == "") && api != nil {
			machineType, image, err := api.lookup(ctx, optional(gceProjectIDPath), lastPathSegment(zone), optional(gceNamePath))
			if err != nil {
				logger.Info("Could not read the machine type and image from the Compute API; grant the agent's service account roles/compute.viewer to report them",
					zap.Error(err))
			}
			if f.instanceType == "" {
				f.instanceType = lastPathSegment(machineType)
			}
			if f.imageID == "" {
				f.imageID = lastPathSegment(image)
			}
		}
		return f, nil
	}
}

// computeAPI reads an instance's machine type and boot image from the Compute API.
type computeAPI interface {
	lookup(ctx context.Context, project, zone, instance string) (machineType, image string, err error)
}

type httpComputeAPI struct {
	baseURL string
	client  *http.Client
}

// newComputeAPI returns a Compute API client that authenticates with the token the
// metadata server issues for the pod's identity (Workload Identity) or the node's.
func newComputeAPI(baseURL string) computeAPI {
	return &httpComputeAPI{
		baseURL: baseURL,
		client:  oauth2.NewClient(context.Background(), google.ComputeTokenSource("")),
	}
}

func (h *httpComputeAPI) get(ctx context.Context, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("compute API %s returned HTTP %d", req.URL.Path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// lookup returns the machine type from instances.get and the source image of the
// boot disk from disks.get. The image is empty when the boot disk was not created
// from an image. Whatever was found is returned together with any error.
func (h *httpComputeAPI) lookup(ctx context.Context, project, zone, instance string) (string, string, error) {
	if project == "" || zone == "" || instance == "" {
		return "", "", errors.New("project, zone or instance name is unavailable")
	}
	var inst struct {
		MachineType string `json:"machineType"`
		Disks       []struct {
			Boot   bool   `json:"boot"`
			Source string `json:"source"`
		} `json:"disks"`
	}
	instanceURL := fmt.Sprintf("%s/projects/%s/zones/%s/instances/%s?fields=%s",
		h.baseURL, url.PathEscape(project), url.PathEscape(zone), url.PathEscape(instance), url.QueryEscape("machineType,disks(boot,source)"))
	if err := h.get(ctx, instanceURL, &inst); err != nil {
		return "", "", err
	}
	for _, d := range inst.Disks {
		if !d.Boot || d.Source == "" {
			continue
		}
		var disk struct {
			SourceImage string `json:"sourceImage"`
		}
		if err := h.get(ctx, d.Source+"?fields=sourceImage", &disk); err != nil {
			return inst.MachineType, "", err
		}
		return inst.MachineType, disk.SourceImage, nil
	}
	return inst.MachineType, "", nil
}

// lastPathSegment turns "projects/123/zones/us-central1-a" into "us-central1-a".
func lastPathSegment(v string) string {
	if i := strings.LastIndex(v, "/"); i >= 0 {
		return v[i+1:]
	}
	return v
}
