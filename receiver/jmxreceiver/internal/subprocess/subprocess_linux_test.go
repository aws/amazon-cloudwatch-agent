// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux

package subprocess

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestApplyOSSpecificCmdModifications(t *testing.T) {
	cmd := exec.Command("true")
	applyOSSpecificCmdModifications(cmd, nil)
	require.Equal(t, syscall.SIGTERM, cmd.SysProcAttr.Pdeathsig)
	require.Nil(t, cmd.SysProcAttr.Credential)

	cmd = exec.Command("true")
	applyOSSpecificCmdModifications(cmd, &Credential{UID: 1000, GID: 1001, Groups: []uint32{1001, 1002}})
	require.Equal(t, syscall.SIGTERM, cmd.SysProcAttr.Pdeathsig)
	require.Equal(t, &syscall.Credential{Uid: 1000, Gid: 1001, Groups: []uint32{1001, 1002}}, cmd.SysProcAttr.Credential)
	require.False(t, cmd.SysProcAttr.Credential.NoSetGroups)
}

func TestSubprocessRunsAsCredential(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("changing the subprocess user needs root")
	}
	config := &Config{
		ExecutablePath: "sh",
		Args:           []string{"-c", "id -u; id -g; id -G; sleep 1"},
		Credential:     &Credential{UID: 65534, GID: 65534, Groups: []uint32{65534}},
	}
	subprocess := NewSubprocess(config, zap.NewNop())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, subprocess.Start(ctx))
	defer func() { require.NoError(t, subprocess.Shutdown(ctx)) }()

	var lines []string
	for len(lines) < 3 {
		select {
		case line := <-subprocess.Stdout:
			lines = append(lines, line)
		case <-ctx.Done():
			t.Fatalf("timed out reading subprocess output, got %v", lines)
		}
	}
	require.Equal(t, []string{"65534", "65534", "65534"}, lines)
}
