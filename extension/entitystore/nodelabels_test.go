// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package entitystore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

type staticHostInfo struct{ f hostFields }

func (s staticHostInfo) GetInstanceID() string       { return s.f.instanceID }
func (s staticHostInfo) GetHostname() string         { return s.f.hostname }
func (s staticHostInfo) GetInstanceType() string     { return s.f.instanceType }
func (s staticHostInfo) GetImageID() string          { return s.f.imageID }
func (s staticHostInfo) GetAvailabilityZone() string { return s.f.availabilityZone }

func gkeNode(labels map[string]string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1", Labels: labels}}
}

var gkeLabels = map[string]string{
	"node.kubernetes.io/instance-type": "e2-medium",
	"topology.kubernetes.io/zone":      "us-central1-a",
	"kubernetes.io/hostname":           "short-name",
}

func newLabelInfo(inner hostFields, node *corev1.Node) *nodeLabelHostInfo {
	cs := fake.NewSimpleClientset()
	if node != nil {
		cs = fake.NewSimpleClientset(node)
	}
	return newNodeLabelHostInfo(staticHostInfo{inner}, cs.CoreV1().Nodes(), "node-1", gkeNodeLabelKeys, zap.NewNop())
}

func TestNodeLabelHostInfo_FillsOnlyEmptyAttributes(t *testing.T) {
	h := newLabelInfo(hostFields{instanceID: "123", hostname: "fqdn.internal"}, gkeNode(gkeLabels))
	assert.Equal(t, "e2-medium", h.GetInstanceType())
	assert.Equal(t, "us-central1-a", h.GetAvailabilityZone())
}

func TestNodeLabelHostInfo_MetadataWins(t *testing.T) {
	h := newLabelInfo(hostFields{instanceType: "n2-standard-4", availabilityZone: "us-east1-b"}, gkeNode(gkeLabels))
	assert.Equal(t, "n2-standard-4", h.GetInstanceType())
	assert.Equal(t, "us-east1-b", h.GetAvailabilityZone())
}

// The label values for these were measured to differ from the metadata server's
// (instance name vs numeric ID, short name vs FQDN) or to not exist (image), so
// they must never be taken from a label.
func TestNodeLabelHostInfo_NeverFallsBackForIDNameOrImage(t *testing.T) {
	h := newLabelInfo(hostFields{}, gkeNode(gkeLabels))
	assert.Empty(t, h.GetInstanceID())
	assert.Empty(t, h.GetHostname())
	assert.Empty(t, h.GetImageID())
}

func TestNodeLabelHostInfo_MissingNodeOrLabel(t *testing.T) {
	assert.Empty(t, newLabelInfo(hostFields{}, nil).GetInstanceType(), "node not found")
	assert.Empty(t, newLabelInfo(hostFields{}, gkeNode(nil)).GetInstanceType(), "label absent")
}

func TestNodeLabelHostInfo_NoKeyConfigured(t *testing.T) {
	cs := fake.NewSimpleClientset(gkeNode(gkeLabels))
	h := newNodeLabelHostInfo(staticHostInfo{}, cs.CoreV1().Nodes(), "node-1", nodeLabelKeys{}, zap.NewNop())
	assert.Empty(t, h.GetInstanceType())
	assert.Empty(t, h.GetAvailabilityZone())
	assert.Empty(t, cs.Actions(), "no API call when no label is configured")
}
