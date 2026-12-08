// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/otelcol"
)

func TestProgramStopWaitsForRunLoop(t *testing.T) {
	var finished atomic.Bool
	p := &program{
		runLoop: func(stop chan struct{}) {
			<-stop
			time.Sleep(100 * time.Millisecond)
			finished.Store(true)
		},
		exit: func(int) { t.Error("exit called after a stop request") },
	}
	require.NoError(t, p.Start(nil))
	require.NoError(t, p.Stop(nil))
	assert.True(t, finished.Load())
}

func TestProgramStopIsBounded(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	p := &program{
		runLoop:     func(chan struct{}) { <-release },
		exit:        func(int) {},
		stopTimeout: 50 * time.Millisecond,
	}
	require.NoError(t, p.Start(nil))
	start := time.Now()
	require.NoError(t, p.Stop(nil))
	assert.Less(t, time.Since(start), time.Second)
}

func TestProgramExitsNonZeroWhenRunLoopEndsUnexpectedly(t *testing.T) {
	codes := make(chan int, 1)
	p := &program{
		runLoop: func(chan struct{}) {},
		exit:    func(code int) { codes <- code },
	}
	require.NoError(t, p.Start(nil))
	select {
	case code := <-codes:
		assert.Equal(t, 1, code)
	case <-time.After(time.Second):
		t.Fatal("exit not called")
	}
}

func TestStopSignals(t *testing.T) {
	assert.Equal(t, []os.Signal{syscall.SIGHUP}, stopSignals(true))
	assert.Contains(t, stopSignals(false), syscall.SIGTERM)
	assert.Contains(t, stopSignals(false), os.Interrupt)
}

func TestCollectorParamsDisableGracefulShutdownInServiceMode(t *testing.T) {
	defer func(v bool) { windowsServiceMode = v }(windowsServiceMode)
	windowsServiceMode = false
	assert.False(t, getCollectorParams(otelcol.Factories{}, otelcol.ConfigProviderSettings{}, nil).DisableGracefulShutdown)
	windowsServiceMode = true
	assert.True(t, getCollectorParams(otelcol.Factories{}, otelcol.ConfigProviderSettings{}, nil).DisableGracefulShutdown)
}

func TestIsFatalRunError(t *testing.T) {
	assert.False(t, isFatalRunError(nil))
	assert.False(t, isFatalRunError(context.Canceled))
	assert.False(t, isFatalRunError(fmt.Errorf("wrapped: %w", context.Canceled)))
	assert.True(t, isFatalRunError(errors.New("exporter shutdown failed")))
}
