// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package common

import (
	"os"

	"github.com/aws/amazon-cloudwatch-agent/cfg/envconfig"
	"github.com/aws/amazon-cloudwatch-agent/translator/config"
	"github.com/aws/amazon-cloudwatch-agent/translator/context"
)

// NeedsNodeMetadataLease reports whether this agent runs on a GKE or AKS node with the OTel Container Insights
// pipeline (OTEL_CI_VERSION is set by the chart). The entitystore extension then publishes the node's metadata as
// a Lease for the cluster scraper to attach to kube-state-metrics series. EKS and EC2 (mode ec2) are not affected,
// and neither are plain GCE and Azure VMs, which have no Kubernetes mode.
func NeedsNodeMetadataLease() bool {
	ctx := context.CurrentContext()
	if ctx.KubernetesMode() == "" || os.Getenv(envconfig.OtelCIVersion) == "" {
		return false
	}
	switch ctx.Mode() {
	case config.ModeGCE, config.ModeAzureVM:
		return true
	}
	return false
}
