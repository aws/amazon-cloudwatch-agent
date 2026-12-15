// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package tail

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// runStopAtEOFTrial tails a file to EOF, appends one line, waits `delay`,
// calls StopAtEOF, and reports whether the appended line was emitted.
func runStopAtEOFTrial(t *testing.T, delay time.Duration) bool {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(path, []byte("first\n"), 0o600))

	tl, err := TailFile(path, Config{
		Logger:    &testLogger{},
		Follow:    true,
		Poll:      true,
		MustExist: true,
	})
	require.NoError(t, err)

	select {
	case l := <-tl.Lines:
		require.Equal(t, "first", l.Text)
		tl.ReleaseLine(l)
	case <-time.After(2 * time.Second):
		t.Fatal("first line not read")
	}
	// Let the tailer reach EOF and block in waitForChanges.
	time.Sleep(50 * time.Millisecond)

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = fmt.Fprintln(f, "last")
	require.NoError(t, err)
	require.NoError(t, f.Close())

	time.Sleep(delay)
	tl.StopAtEOF()

	got := false
	timeout := time.After(2 * time.Second)
	for {
		select {
		case l, ok := <-tl.Lines:
			if !ok {
				return got
			}
			if l.Text == "last" {
				got = true
			}
			tl.ReleaseLine(l)
		case <-tl.Dead():
			// drain anything left
			for {
				select {
				case l, ok := <-tl.Lines:
					if !ok {
						return got
					}
					if l.Text == "last" {
						got = true
					}
				default:
					return got
				}
			}
		case <-timeout:
			tl.Stop()
			return got
		}
	}
}

func TestStopAtEOFReadsWriteBeforeStop(t *testing.T) {
	const trials = 20
	lost := 0
	for i := 0; i < trials; i++ {
		if !runStopAtEOFTrial(t, 0) {
			lost++
		}
	}
	if lost > 0 {
		t.Errorf("line written before StopAtEOF was dropped in %d of %d trials", lost, trials)
	}
}

func TestStopAtEOFReadsWriteBeforeStopAfterPoll(t *testing.T) {
	const trials = 5
	for i := 0; i < trials; i++ {
		require.True(t, runStopAtEOFTrial(t, 500*time.Millisecond), "trial %d", i)
	}
}
