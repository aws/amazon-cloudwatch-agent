// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build !linux

package jmxreceiver // import "github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver"

import (
	"go.uber.org/zap"

	"github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver/internal/subprocess"
)

// subprocessCredential returns nil: outside Linux the JMX subprocess runs as the collector's user.
func subprocessCredential(_ *zap.Logger) *subprocess.Credential {
	return nil
}

func warnIfUnreadable(_ *zap.Logger, _ *subprocess.Credential, _ map[string]string) {}
