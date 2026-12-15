// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package subprocess // import "github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver/internal/subprocess"

import (
	"os"
	"os/exec"
)

func applyOSSpecificCmdModifications(_ *exec.Cmd, _ *Credential) {}

// checkSignal returns nil: outside Linux the subprocess always runs as the collector's user.
func checkSignal(_ *os.Process) error {
	return nil
}
