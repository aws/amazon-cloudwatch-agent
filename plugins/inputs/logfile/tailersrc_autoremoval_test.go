// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package logfile

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-cloudwatch-agent/internal/state"
	"github.com/aws/amazon-cloudwatch-agent/logs"
	"github.com/aws/amazon-cloudwatch-agent/plugins/inputs/logfile/constants"
	"github.com/aws/amazon-cloudwatch-agent/plugins/inputs/logfile/tail"
	"github.com/aws/amazon-cloudwatch-agent/tool/util"
)

func newAutoRemovalTailerSrc(t *testing.T, name string, deletionWait time.Duration, output func(logs.LogEvent)) (*tailerSrc, chan struct{}) {
	t.Helper()
	cfg := tail.Config{
		ReOpen:      false,
		Follow:      true,
		Location:    &tail.SeekInfo{Whence: io.SeekStart, Offset: 0},
		MustExist:   true,
		Poll:        true,
		MaxLineSize: constants.DefaultMaxEventSize,
	}
	if deletionWait > 0 {
		cfg.DeletionCheckInterval = deletionWait / 5
		cfg.DeletionWait = deletionWait
	}
	tailer, err := tail.TailFile(name, cfg)
	require.NoError(t, err)

	m := state.NewFileRangeManager(state.ManagerConfig{
		StateFileDir: t.TempDir(),
		Name:         filepath.Base(name),
	})
	ts := NewTailerSrc(
		t.Name(), t.Name(), "destination", m, 0,
		util.InfrequentAccessLogGroupClass, name, tailer,
		true, // AutoRemoval
		nil, nil,
		func(s string) (time.Time, string) { return time.Now(), s },
		nil, constants.DefaultMaxEventSize, 1, "",
	)
	t.Cleanup(ts.Stop)

	exited := make(chan struct{})
	ts.SetOutput(func(evt logs.LogEvent) {
		if evt == nil {
			close(exited)
			return
		}
		output(evt)
	})
	return ts, exited
}

func TestTailerSrcAutoRemovalRemovesTailedFile(t *testing.T) {
	name := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(name, []byte(strings.Repeat("line\n", 10)), 0600))

	reading := make(chan struct{}, 1)
	ts, exited := newAutoRemovalTailerSrc(t, name, 0, func(_ logs.LogEvent) {
		select {
		case reading <- struct{}{}:
		default:
		}
	})
	select {
	case <-reading:
	case <-time.After(5 * time.Second):
		t.Fatal("tailer src did not start reading")
	}
	ts.tailer.StopAtEOF()

	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("tailer src did not exit")
	}
	_, err := os.Stat(name)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestTailerSrcAutoRemovalKeepsRecreatedFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("legacy Windows delete semantics keep the name reserved while the agent holds the file")
	}
	name := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(name, []byte(strings.Repeat("line\n", 10)), 0600))

	block := make(chan struct{})
	reading := make(chan struct{}, 1)
	ts, exited := newAutoRemovalTailerSrc(t, name, 0, func(_ logs.LogEvent) {
		select {
		case reading <- struct{}{}:
		default:
		}
		<-block
	})
	select {
	case <-reading:
	case <-time.After(5 * time.Second):
		t.Fatal("tailer src did not start reading")
	}
	ts.tailer.StopAtEOF()

	require.NoError(t, os.Remove(name))
	require.NoError(t, os.WriteFile(name, []byte("new\n"), 0600))
	close(block)

	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("tailer src did not exit")
	}
	content, err := os.ReadFile(name)
	require.NoError(t, err, "auto_removal deleted a file recreated under the tailed name")
	assert.Equal(t, "new\n", string(content))
}

func TestTailerSrcAutoRemovalSkipsAbandonedFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("legacy Windows delete semantics keep the name reserved while the agent holds the file")
	}
	var logBuf syncBuffer
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	name := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(name, []byte(strings.Repeat("line\n", 100)), 0600))

	block := make(chan struct{})
	var unblock sync.Once
	t.Cleanup(func() { unblock.Do(func() { close(block) }) })
	reading := make(chan struct{}, 1)
	ts, exited := newAutoRemovalTailerSrc(t, name, 500*time.Millisecond, func(_ logs.LogEvent) {
		select {
		case reading <- struct{}{}:
		default:
		}
		<-block
	})
	select {
	case <-reading:
	case <-time.After(5 * time.Second):
		t.Fatal("tailer src did not start reading")
	}
	ts.tailer.StopAtEOF()

	require.NoError(t, os.Remove(name))
	require.NoError(t, os.WriteFile(name, []byte("new\n"), 0600))

	select {
	case <-ts.tailer.Dead():
	case <-time.After(5 * time.Second):
		t.Fatal("tailer kept the deleted file open after StopAtEOF")
	}
	assert.True(t, ts.tailer.Abandoned())

	unblock.Do(func() { close(block) })
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("tailer src did not exit")
	}
	content, err := os.ReadFile(name)
	require.NoError(t, err)
	assert.Equal(t, "new\n", string(content))
	assert.Contains(t, logBuf.String(), "file was deleted before it was fully tailed")
}

func TestTailerSrcAutoRemovalKeepsFileOnStop(t *testing.T) {
	name := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(name, []byte(strings.Repeat("line\n", 100)), 0600))

	block := make(chan struct{})
	var unblock sync.Once
	t.Cleanup(func() { unblock.Do(func() { close(block) }) })
	reading := make(chan struct{}, 1)
	ts, exited := newAutoRemovalTailerSrc(t, name, 0, func(_ logs.LogEvent) {
		select {
		case reading <- struct{}{}:
		default:
		}
		<-block
	})
	select {
	case <-reading:
	case <-time.After(5 * time.Second):
		t.Fatal("tailer src did not start reading")
	}

	// The destination stops while the file is only partly read.
	ts.Stop()
	unblock.Do(func() { close(block) })
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("tailer src did not exit")
	}
	_, err := os.Stat(name)
	assert.NoError(t, err, "auto_removal deleted a file that was not fully tailed")
	select {
	case <-ts.tailer.Dead():
	case <-time.After(5 * time.Second):
		t.Fatal("tailer kept running after its source stopped")
	}
}
