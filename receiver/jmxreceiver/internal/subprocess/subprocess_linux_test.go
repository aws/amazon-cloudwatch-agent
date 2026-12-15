// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux

package subprocess

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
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

	require.Equal(t, []string{"65534", "65534", "65534"}, readLines(ctx, t, subprocess, 3))
}

// readLines reads n lines of subprocess output.
func readLines(ctx context.Context, t *testing.T, subprocess *Subprocess, n int) []string {
	t.Helper()
	var lines []string
	for len(lines) < n {
		select {
		case line := <-subprocess.Stdout:
			lines = append(lines, line)
		case <-ctx.Done():
			t.Fatalf("timed out reading subprocess output, got %v", lines)
		}
	}
	return lines
}

func TestSubprocessRunsAsCollectorUserWhenStartIsDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root is permitted to start the subprocess as another user")
	}
	config := &Config{
		ExecutablePath: "sh",
		Args:           []string{"-c", "cat; echo; id -u; sleep 1"},
		StdInContents:  "config",
		Credential:     &Credential{UID: 65534, GID: 65534},
	}
	core, logs := observer.New(zap.WarnLevel)
	subprocess := NewSubprocess(config, zap.New(core))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, subprocess.Start(ctx))
	defer func() { require.NoError(t, subprocess.Shutdown(ctx)) }()

	require.Equal(t, []string{"config", strconv.Itoa(os.Getuid())}, readLines(ctx, t, subprocess, 2))
	require.Equal(t, 1, logs.FilterMessageSnippet("Running the subprocess as the collector's user").Len())
	require.Same(t, config.Credential, subprocess.config.Credential)
}

func TestSubprocessRunsAsCollectorUserWhenSignalIsDenied(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("changing the subprocess user needs root")
	}
	config := &Config{
		ExecutablePath: "sh",
		Args:           []string{"-c", `input=$(cat); echo "input:$input"; id -u; sleep 1`},
		StdInContents:  "config",
		Credential:     &Credential{UID: 65534, GID: 65534, Groups: []uint32{65534}},
	}
	core, logs := observer.New(zap.WarnLevel)
	subprocess := NewSubprocess(config, zap.New(core))
	var checked []int
	subprocess.checkSignal = func(p *os.Process) error {
		checked = append(checked, p.Pid)
		return syscall.EPERM
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, subprocess.Start(ctx))
	defer func() { require.NoError(t, subprocess.Shutdown(ctx)) }()

	// The first process, as 65534, gets no input and exits. The second runs as root with the input.
	require.Equal(t, []string{"input:", "65534", "input:config", "0"}, readLines(ctx, t, subprocess, 4))
	require.Len(t, checked, 1)
	require.Equal(t, 1, logs.FilterMessageSnippet("Running the subprocess as the collector's user").Len())
}
