// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package entitystore

import (
	"context"
	"time"

	"go.uber.org/zap"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
)

const nodeLabelGetTimeout = 5 * time.Second

// nodeLabelKeys names the node labels that stand in for attributes the cloud's
// instance metadata did not provide. Only attributes whose label value was verified
// to equal the metadata value on a live cluster may be listed; an empty key means
// no fallback for that attribute.
type nodeLabelKeys struct {
	instanceType     string
	availabilityZone string
}

// gkeNodeLabelKeys: on GKE node.kubernetes.io/instance-type equals the machine type
// and topology.kubernetes.io/zone equals the zone reported by the metadata server.
// The host ID (the Node's providerID carries the instance name, not the numeric ID),
// the host name (the label is the short name, the metadata server returns the FQDN)
// and the image ID (there is no label) are deliberately not covered.
var gkeNodeLabelKeys = nodeLabelKeys{
	instanceType:     "node.kubernetes.io/instance-type",
	availabilityZone: "topology.kubernetes.io/zone",
}

// azureNodeLabelKeys: on AKS node.kubernetes.io/instance-type equals IMDS vmSize
// exactly, case included. The zone label is the fault domain ("0") when the node
// pool has no availability zones, where IMDS reports no zone, so it is not used.
// The host name label equals the computer name but not compute.name, the image has
// no equivalent label, and the host ID is not in any label.
var azureNodeLabelKeys = nodeLabelKeys{
	instanceType: "node.kubernetes.io/instance-type",
}

// nodeLabelHostInfo returns the wrapped HostInfo's values and, only where one is
// empty, the value of the configured node label.
type nodeLabelHostInfo struct {
	HostInfo
	nodes    corev1client.NodeInterface
	nodeName string
	keys     nodeLabelKeys
	logger   *zap.Logger
}

var _ HostInfo = (*nodeLabelHostInfo)(nil)

func newNodeLabelHostInfo(inner HostInfo, nodes corev1client.NodeInterface, nodeName string, keys nodeLabelKeys, logger *zap.Logger) *nodeLabelHostInfo {
	return &nodeLabelHostInfo{HostInfo: inner, nodes: nodes, nodeName: nodeName, keys: keys, logger: logger}
}

func (n *nodeLabelHostInfo) GetInstanceType() string {
	if v := n.HostInfo.GetInstanceType(); v != "" {
		return v
	}
	return n.label(n.keys.instanceType)
}

func (n *nodeLabelHostInfo) GetAvailabilityZone() string {
	if v := n.HostInfo.GetAvailabilityZone(); v != "" {
		return v
	}
	return n.label(n.keys.availabilityZone)
}

func (n *nodeLabelHostInfo) label(key string) string {
	if key == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), nodeLabelGetTimeout)
	defer cancel()
	node, err := n.nodes.Get(ctx, n.nodeName, metav1.GetOptions{})
	if err != nil {
		n.logger.Debug("Could not read the node to fall back to its label", zap.String("node", n.nodeName), zap.String("label", key), zap.Error(err))
		return ""
	}
	return node.Labels[key]
}
