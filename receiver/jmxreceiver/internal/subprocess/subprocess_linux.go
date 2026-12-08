// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package subprocess // import "github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver/internal/subprocess"

import (
	"os/exec"
	"syscall"
)

func applyOSSpecificCmdModifications(cmd *exec.Cmd, credential *Credential) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		// This is Linux-specific and will cause the subprocess to be killed by the OS if
		// the collector dies
		Pdeathsig: syscall.SIGTERM,
	}
	if credential != nil {
		// NoSetGroups stays false, so the subprocess gets exactly these supplementary
		// groups and none of the collector's.
		cmd.SysProcAttr.Credential = &syscall.Credential{
			Uid:    credential.UID,
			Gid:    credential.GID,
			Groups: credential.Groups,
		}
	}
}
