// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package logfile

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-cloudwatch-agent/internal/logscommon"
	"github.com/aws/amazon-cloudwatch-agent/internal/state"
	"github.com/aws/amazon-cloudwatch-agent/logs"
	"github.com/aws/amazon-cloudwatch-agent/plugins/inputs/logfile/constants"
	"github.com/aws/amazon-cloudwatch-agent/plugins/inputs/logfile/tail"
	"github.com/aws/amazon-cloudwatch-agent/profiler"
	"github.com/aws/amazon-cloudwatch-agent/tool/util"
)

type tailerTestResources struct {
	done      *chan struct{}
	consumed  *int32
	file      *os.File
	statefile *os.File
	tailer    *tail.Tail
	ts        *tailerSrc
}

func TestTailerSrc(t *testing.T) {
	original := multilineWaitPeriod
	defer resetState(original)

	file, err := createTempFile("", "tailsrctest-*.log")
	defer os.Remove(file.Name())
	require.NoError(t, err, fmt.Sprintf("Failed to create temp file: %v", err))

	statefile, err := os.CreateTemp("", "tailsrctest-state-*.log")
	defer os.Remove(statefile.Name())
	require.NoError(t, err, fmt.Sprintf("Failed to create temp file: %v", err))
	// tail.OpenFileCount is a process-global shared by every tailer in the test
	// binary. Other tests in this package leave polling tailers open/reopening it
	// after they return, so this tailer's exact contribution can't be asserted
	// here without flaking. The open/close accounting is covered deterministically
	// in isolation by the tail package (tail_test.go), and the event-reading
	// assertions below already prove the file was opened. beforeCount is kept only
	// for the tolerant "count returns to <= baseline" check at the end.
	beforeCount := tail.OpenFileCount.Load()
	tailer, err := tail.TailFile(file.Name(),
		tail.Config{
			ReOpen:      false,
			Follow:      true,
			Location:    &tail.SeekInfo{Whence: io.SeekStart, Offset: 0},
			MustExist:   true,
			Pipe:        false,
			Poll:        true,
			MaxLineSize: constants.DefaultMaxEventSize,
			IsUTF16:     false,
		})

	require.NoError(t, err, fmt.Sprintf("Failed to create tailer src for file %v with error: %v", file, err))

	stateCfg := state.ManagerConfig{
		StateFileDir: filepath.Dir(statefile.Name()),
		Name:         filepath.Base(statefile.Name()),
	}
	m := state.NewFileRangeManager(stateCfg)

	ts := NewTailerSrc(
		"groupName",
		"streamName",
		"destination",
		m,
		0,
		util.InfrequentAccessLogGroupClass,
		"tailsrctest-*.log",
		tailer,
		false, // AutoRemoval
		regexp.MustCompile("^[\\S]").MatchString,
		nil,
		parseRFC3339Timestamp,
		nil, // encoding
		constants.DefaultMaxEventSize,
		1,
		"",
	)

	multilineWaitPeriod = 100 * time.Millisecond

	// Create test data with various sizes
	lines := []string{
		logLine("A", 100, time.Now()),      // Small log (100 bytes)
		logLine("B", 256*1024, time.Now()), // 256KB log
		logLine("C", 512*1024, time.Now()), // 512KB log
		// Multiline log - with our buffer changes, this might be handled differently
		// so we'll make it smaller to ensure it's processed as a single event
		logLine("M", 1023, time.Now()) + strings.Repeat("\n "+logLine("M", 100, time.Time{}), 10),
	}

	// Channel to track received events
	eventCh := make(chan logs.LogEvent, 100)

	// Set up the output function
	ts.SetOutput(func(evt logs.LogEvent) {
		if evt == nil {
			return
		}
		eventCh <- evt
	})

	// Write the test data to the file
	for _, line := range lines {
		_, err := file.WriteString(line + "\n")
		require.NoError(t, err)
	}
	file.Sync()

	// Give the tailer some time to process the file
	time.Sleep(10 * time.Second)

	// Check the received events
	close(eventCh)
	receivedEvents := make([]logs.LogEvent, 0)
	for evt := range eventCh {
		receivedEvents = append(receivedEvents, evt)
	}

	// Verify we received the expected number of events
	require.Equal(t, len(lines), len(receivedEvents), "Should have received all events")

	// Verify the content of the events
	for i, evt := range receivedEvents {
		msg := evt.Message()
		expectedMsg := lines[i]

		require.Equal(t, expectedMsg, msg, fmt.Sprintf("Log Event %d doesn't match exactly", i))
	}

	// Removal of log file should stop tailerSrc and Tail.
	err = os.Remove(file.Name())
	require.NoError(t, err, fmt.Sprintf("Failed to remove log file '%v': %v", file.Name(), err))

	// Most test functions do not wait for the Tail to close the file.
	// They rely on Tail to detect file deletion and close the file.
	// So the count might be nonzero due to previous test cases.
	assert.Eventually(t, func() bool { return tail.OpenFileCount.Load() <= beforeCount }, 3*time.Second, time.Second)
}

func TestEventDoneCallback(t *testing.T) {
	original := multilineWaitPeriod
	defer resetState(original)

	file, err := createTempFile("", "tailsrctest-*.log")
	defer os.Remove(file.Name())
	require.NoError(t, err, fmt.Sprintf("Failed to create temp file: %v", err))

	statefile, err := os.CreateTemp("", "tailsrctest-state-*.log")
	defer os.Remove(statefile.Name())
	require.NoError(t, err, fmt.Sprintf("Failed to create temp file: %v", err))

	tailer, err := tail.TailFile(file.Name(),
		tail.Config{
			ReOpen:      false,
			Follow:      true,
			Location:    &tail.SeekInfo{Whence: io.SeekStart, Offset: 0},
			MustExist:   true,
			Pipe:        false,
			Poll:        true,
			MaxLineSize: constants.DefaultMaxEventSize,
			IsUTF16:     false,
		})

	require.NoError(t, err, fmt.Sprintf("Failed to create tailer src for file %v with error: %v", file, err))

	stateCfg := state.ManagerConfig{
		StateFileDir: filepath.Dir(statefile.Name()),
		Name:         filepath.Base(statefile.Name()),
	}
	stateFilePath := stateCfg.StateFilePath()
	m := state.NewFileRangeManager(stateCfg)

	ts := NewTailerSrc(
		"groupName",
		"streamName",
		"destination",
		m,
		0,
		util.InfrequentAccessLogGroupClass,
		"tailsrctest-*.log",
		tailer,
		false, // AutoRemoval
		regexp.MustCompile("^[\\S]").MatchString,
		nil,
		parseRFC3339Timestamp,
		nil, // encoding
		constants.DefaultMaxEventSize,
		1,
		"",
	)
	multilineWaitPeriod = 100 * time.Millisecond

	done := make(chan struct{})

	i := 0
	ts.SetOutput(func(evt logs.LogEvent) {
		if evt == nil {
			close(done)
			return
		}
		sle, ok := evt.(logs.StatefulLogEvent)
		assert.True(t, ok)
		sle.Done()
		i++
		switch i {
		case 10:
			// Test before first truncate
			time.Sleep(1 * time.Second)
			b, err := os.ReadFile(stateFilePath)
			require.NoError(t, err, fmt.Sprintf("Failed to read state file: %v", err))
			offset, err := strconv.Atoi(string(bytes.Split(b, []byte("\n"))[0]))
			require.NoError(t, err, fmt.Sprintf("Failed to parse offset: %v, from '%s'", err, b))
			require.Equal(t, offset, 1010, fmt.Sprintf("Wrong offset %v is written to state file, expecting 1010", offset))
		case 15:
			// Test after first truncate, saved offset should decrease
			time.Sleep(1 * time.Second)
			log.Println(stateFilePath)
			b, err := os.ReadFile(stateFilePath)
			require.NoError(t, err, fmt.Sprintf("Failed to read state file: %v", err))
			file_parts := bytes.Split(b, []byte("\n"))
			log.Println("file_parts: ", file_parts)
			file_string := string(file_parts[0])
			log.Println("file_string: ", file_string)
			offset, err := strconv.Atoi(file_string)
			require.NoError(t, err, fmt.Sprintf("Failed to parse offset: %v, from '%s'", err, b))
			require.Equal(t, offset, 505, fmt.Sprintf("Wrong offset %v is written to state file, after truncate and write shorter logs expecting 505", offset))
		case 35:
			time.Sleep(1 * time.Second)
			b, err := os.ReadFile(stateFilePath)
			require.NoError(t, err, fmt.Sprintf("Failed to read state file: %v", err))
			offset, err := strconv.Atoi(string(bytes.Split(b, []byte("\n"))[0]))
			require.NoError(t, err, fmt.Sprintf("Failed to parse offset: %v, from '%s'", err, b))
			require.Equal(t, offset, 2020, fmt.Sprintf("Wrong offset %v is written to state file, after truncate and write shorter logs expecting 2022", offset))
		}
	})

	// Write 100 lines (save state should record 1010 bytes)
	for i := 0; i < 10; i++ {
		fmt.Fprintln(file, logLine("A", 100, time.Now()))
	}
	log.Println("Wait 1 seconds before truncate")
	time.Sleep(1 * time.Second)

	// First truncate then write 50 lines (save state should record 505 bytes)

	log.Println("Truncate file")
	err = file.Truncate(0)
	require.NoError(t, err, fmt.Sprintf("Failed to truncate log file '%v': %v", file.Name(), err))

	log.Println("Sleep before write")
	time.Sleep(1 * time.Second)
	file.Seek(io.SeekStart, 0)
	log.Println("Write for 505")
	for i := 0; i < 5; i++ {
		fmt.Fprintln(file, logLine("B", 100, time.Now()))
	}

	log.Println("Wait 5 seconds before truncate")
	time.Sleep(5 * time.Second)
	log.Println("Truncate then write 20 lines")

	// Second truncate then write 20 lines (save state should record 2020 bytes)
	err = file.Truncate(0)
	require.NoError(t, err, fmt.Sprintf("failed to truncate log file '%v': %v", file.Name(), err))

	time.Sleep(1 * time.Second)
	file.Seek(io.SeekStart, 0)
	for i := 0; i < 20; i++ {
		fmt.Fprintln(file, logLine("C", 100, time.Now()))
	}
	time.Sleep(3 * time.Second)

	// Removal of log file should stop tailersrc
	err = os.Remove(file.Name())
	require.NoError(t, err, fmt.Sprintf("failed to remove log file '%v': %v", file.Name(), err))

	<-done
	require.GreaterOrEqual(t, i, 35, fmt.Sprintf("Not enough logs have been processed, only %v are processed", i))
}

func TestTailerSrcFiltersSingleLineLogs(t *testing.T) {
	original := multilineWaitPeriod
	defer resetState(original)
	resources := setupTailer(t, nil, constants.DefaultMaxEventSize, false, "")
	defer teardown(resources)

	n := 100
	matchedLog := "ERROR: this has an error in it."
	unmatchedLog := "Some other log message"
	publishLogsToFile(resources.file, matchedLog, unmatchedLog, n, 0)

	// Removal of log file should stop tailersrc
	err := os.Remove(resources.file.Name())
	require.NoError(t, err, fmt.Sprintf("Failed to remove log file '%v': %v", resources.file.Name(), err))

	<-*resources.done
	assertExpectedLogsPublished(t, n, int(*resources.consumed))
}

func TestTailerSrcFiltersMultiLineLogs(t *testing.T) {
	original := multilineWaitPeriod
	defer resetState(original)
	resources := setupTailer(
		t,
		regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}[Z+\-]\d{2}:\d{2}`).MatchString,
		constants.DefaultMaxEventSize,
		false, "",
	)
	defer teardown(resources)

	n := 20
	// create log messages ahead of time to save compute time
	buf := bytes.Buffer{}
	buf.WriteString("This has a matching log in the middle of it")
	buf.WriteString(strings.Repeat("\nfoo", 2))
	buf.WriteString("\nHere is the ERROR that should be matched")
	buf.WriteString(strings.Repeat("\nfoo", 2))
	matchedLog := buf.String()
	buf.Reset()

	unmatchedLog := "This should not be matched." + strings.Repeat("\nbar", 5)

	publishLogsToFile(resources.file, matchedLog, unmatchedLog, n, 100)

	// Removal of log file should stop tailersrc
	err := os.Remove(resources.file.Name())
	require.NoError(t, err, fmt.Sprintf("Failed to remove log file '%v': %v", resources.file.Name(), err))

	<-*resources.done
	assertExpectedLogsPublished(t, n, int(*resources.consumed))
}

func parseRFC3339Timestamp(line string) (time.Time, string) {
	// Use RFC3339 for testing `2006-01-02T15:04:05Z07:00`
	re := regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}[Z+\-]\d{2}:\d{2}`)
	tstr := re.FindString(line)
	var t time.Time
	if tstr != "" {
		t, _ = time.Parse(time.RFC3339, tstr)
	}
	return t, line
}

func logLine(s string, l int, t time.Time) string {
	line := ""
	if !t.IsZero() {
		line += t.Format(time.RFC3339) + " "
	}

	if s == "" {
		s = "A"
	}

	line += strings.Repeat(s, l/len(s)+1)
	line = line[:l]
	return line
}

func logWithTimestampPrefix(s string) string {
	return fmt.Sprintf("%v - %s", time.Now().Format(time.RFC3339), s)
}

func setupTailer(t *testing.T, multiLineFn func(string) bool, maxEventSize int, autoRemoval bool, backpressureDrop logscommon.BackpressureMode) tailerTestResources {
	done := make(chan struct{})
	var consumed int32
	file, err := createTempFile("", "tailsrctest-*.log")
	require.NoError(t, err, fmt.Sprintf("Failed to create temp file: %v", err))
	statefile, err := createTempFile("", "tailsrctest-state-*.log")
	require.NoError(t, err, fmt.Sprintf("Failed to create temp file: %v", err))

	tailer, err := tail.TailFile(file.Name(),
		tail.Config{
			ReOpen:      false,
			Follow:      true,
			Location:    &tail.SeekInfo{Whence: io.SeekStart, Offset: 0},
			MustExist:   true,
			Pipe:        false,
			Poll:        true,
			MaxLineSize: maxEventSize,
			IsUTF16:     false,
		})

	require.NoError(t, err, fmt.Sprintf("Failed to create tailer src for file %v with error: %v", file, err))

	config := &FileConfig{
		LogGroupName:  t.Name(),
		LogStreamName: t.Name(),
		Filters: []*LogFilter{
			{
				Type:       includeFilterType,
				Expression: "ERROR", // only match error logs
			},
		},
	}
	err = config.init()
	assert.NoError(t, err)

	stateCfg := state.ManagerConfig{
		StateFileDir: filepath.Dir(statefile.Name()),
		Name:         filepath.Base(statefile.Name()),
	}
	m := state.NewFileRangeManager(stateCfg)

	ts := NewTailerSrc(
		t.Name(),
		t.Name(),
		"destination",
		m,
		0,
		util.InfrequentAccessLogGroupClass,
		"tailsrctest-*.log",
		tailer,
		autoRemoval,
		multiLineFn,
		config.Filters,
		parseRFC3339Timestamp,
		nil, // encoding
		maxEventSize,
		1,
		backpressureDrop,
	)

	ts.SetOutput(func(evt logs.LogEvent) {
		if evt == nil {
			close(done)
			return
		}
		atomic.AddInt32(&consumed, 1)
		evt.Done()
	})

	return tailerTestResources{
		done:      &done,
		consumed:  &consumed,
		file:      file,
		statefile: statefile,
		tailer:    tailer,
		ts:        ts,
	}
}

func publishLogsToFile(file *os.File, matchedLog, unmatchedLog string, n, multiLineWaitMs int) {
	var sleepDuration time.Duration
	if multiLineWaitMs > 0 {
		multilineWaitPeriod = time.Duration(multiLineWaitMs) * time.Millisecond
		sleepDuration = time.Duration(multiLineWaitMs*10) * time.Millisecond
	}

	for i := 0; i < n; i++ {
		mod := i % 2
		if mod == 0 {
			fmt.Fprintln(file, logWithTimestampPrefix(unmatchedLog))
		} else {
			fmt.Fprintln(file, logWithTimestampPrefix(matchedLog))
		}
		if multiLineWaitMs > 0 {
			time.Sleep(sleepDuration)
		} else {
			time.Sleep(multilineWaitPeriod)
		}
	}
}

func assertExpectedLogsPublished(t *testing.T, total, numConsumed int) {
	// Atomic recommends synchronization functions is better done with channels or the facilities of the sync package
	// Therefore, the count will fluctuate and not equal with the expect consumed.
	assert.LessOrEqual(t, numConsumed, total/2)
	stats := profiler.Profiler.GetStats()
	statKey := fmt.Sprintf("logfile_%s_%s_messages_dropped", t.Name(), t.Name())
	if val, ok := stats[statKey]; !ok {
		t.Error("Missing profiled stat")
	} else {
		assert.LessOrEqual(t, int(val), total/2)
	}
}

func resetState(originWaitDuration time.Duration) {
	multilineWaitPeriod = originWaitDuration
	profiler.Profiler.ReportAndClear()
}

func teardown(resources tailerTestResources) {
	if resources.file != nil {
		resources.file.Close()
	}
	if resources.statefile != nil {
		resources.statefile.Close()
	}
	os.Remove(resources.file.Name())
	os.Remove(resources.statefile.Name())

	// Wait for file operations to complete
	time.Sleep(100 * time.Millisecond)
}

func TestTailerSrcCloseFileDescriptorOnBufferBlock(t *testing.T) {
	resources := setupTailer(t, nil, constants.DefaultMaxEventSize, false, logscommon.LogBackpressureModeFDRelease)

	doneCh := make(chan struct{})
	var consumed int32
	blockCh := make(chan struct{})

	defer func() {
		close(blockCh)
		time.Sleep(100 * time.Millisecond)
		resources.ts.Stop()
		<-doneCh
		teardown(resources)
	}()

	initialCount := tail.OpenFileCount.Load()
	resources.ts.SetOutput(func(evt logs.LogEvent) {
		if evt == nil {
			close(doneCh)
			return
		}
		atomic.AddInt32(&consumed, 1)
		t.Logf("Processed log: %s", evt.Message())
		select {
		case <-blockCh:
			return
		default:
			<-blockCh
		}
	})

	// Write logs to fill the buffer
	logCount := defaultBufferSize + 5
	for i := 0; i < logCount; i++ {
		_, err := fmt.Fprintf(resources.file, "ERROR: Test log line %d\n", i)
		require.NoError(t, err)
	}
	resources.file.Sync()

	// Wait for buffer to fill and file operations to complete
	maxRetries := 10
	var currentCount int64
	for i := 0; i < maxRetries; i++ {
		time.Sleep(100 * time.Millisecond)
		currentCount = tail.OpenFileCount.Load()
		if currentCount <= initialCount {
			break
		}
	}

	t.Logf("OpenFileCount after buffer full: %d", currentCount)
	assert.LessOrEqual(t, currentCount, initialCount, "File count should not increase when buffer is full")

	// Allow processing to continue
	for i := 0; i < 3; i++ {
		blockCh <- struct{}{}
		time.Sleep(50 * time.Millisecond)
		currentCount = tail.OpenFileCount.Load()
		t.Logf("OpenFileCount during processing %d: %d", i, currentCount)
	}

	// Verify that some logs were processed
	processedCount := atomic.LoadInt32(&consumed)
	t.Logf("Processed %d logs", processedCount)
	assert.Greater(t, processedCount, int32(0), "Should have processed some logs")

	// Final check of OpenFileCount
	finalCount := tail.OpenFileCount.Load()
	assert.LessOrEqual(t, finalCount, initialCount, "File count should not increase")
}

// syncBuffer is a bytes.Buffer that is safe to write from the tailer goroutine while the test reads it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestTailerSrcMultiLineGroupSplitAtLineBoundaries checks that a multi-line group that would exceed maxEventSize is
// published as several events, each within maxEventSize and cut between lines, with no line dropped, including a
// whitespace-led tail chunk of a line longer than maxEventSize. It also checks the offsets, the stat and the log.
func TestTailerSrcMultiLineGroupSplitAtLineBoundaries(t *testing.T) {
	original := multilineWaitPeriod
	defer resetState(original)
	// log.SetOutput is process-global, so this test must not run in parallel (it does not call t.Parallel).
	logOutput := &syncBuffer{}
	log.SetOutput(logOutput)
	defer log.SetOutput(os.Stderr)

	const maxEventSize = 100
	file, err := createTempFile("", "tailsrctest-*.log")
	require.NoError(t, err)
	defer os.Remove(file.Name())
	statefile, err := createTempFile("", "tailsrctest-state-*.log")
	require.NoError(t, err)
	defer os.Remove(statefile.Name())

	tailer, err := tail.TailFile(file.Name(), tail.Config{
		ReOpen:      false,
		Follow:      true,
		Location:    &tail.SeekInfo{Whence: io.SeekStart, Offset: 0},
		MustExist:   true,
		Pipe:        false,
		Poll:        true,
		MaxLineSize: maxEventSize,
		IsUTF16:     false,
	})
	require.NoError(t, err)
	m := state.NewFileRangeManager(state.ManagerConfig{
		StateFileDir: filepath.Dir(statefile.Name()),
		Name:         filepath.Base(statefile.Name()),
	})
	isMLStart := regexp.MustCompile(`^[\S]`).MatchString
	ts := NewTailerSrc(
		t.Name(), t.Name(), "destination", m, 0,
		util.InfrequentAccessLogGroupClass, "tailsrctest-*.log", tailer,
		false, // AutoRemoval
		isMLStart,
		nil,
		parseRFC3339Timestamp,
		nil, // encoding
		maxEventSize,
		1,
		"",
	)
	// The tailer flushes a pending group after 5 quiet ticks, so 200ms gives 1s of slack before a slow CI host fires the
	// timeout mid-group and splits a written group into two events. The test is about size-based splits, not timing.
	multilineWaitPeriod = 200 * time.Millisecond

	// A group of 30 short lines (about 400 bytes), a line longer than maxEventSize whose tail chunk starts with a
	// space, and a final group.
	var lines []string
	lines = append(lines, "START one")
	for i := 0; i < 30; i++ {
		lines = append(lines, fmt.Sprintf(" continuation %02d", i))
	}
	lines = append(lines, strings.Repeat("L", maxEventSize)+" tail of a long line")
	lines = append(lines, "START two", " last continuation")

	eventCh := make(chan logs.LogEvent, 100)
	ts.SetOutput(func(evt logs.LogEvent) {
		if evt != nil {
			eventCh <- evt
		}
	})
	written := 0
	for _, line := range lines {
		n, err := file.WriteString(line + "\n")
		require.NoError(t, err)
		written += n
	}
	require.NoError(t, file.Sync())

	// The tailer delivers a line longer than maxEventSize as chunks of maxEventSize bytes.
	var chunks []string
	for _, line := range lines {
		for len(line) > maxEventSize {
			chunks = append(chunks, line[:maxEventSize])
			line = line[maxEventSize:]
		}
		chunks = append(chunks, line)
	}
	// The expected events: a continuation line is appended unless that would exceed maxEventSize, in which case it
	// starts a new event.
	var expected []string
	cuts := 0
	buf := ""
	for _, chunk := range chunks {
		switch {
		case isMLStart(chunk) || buf == "":
			if buf != "" {
				expected = append(expected, buf)
			}
			buf = chunk
		case len(buf)+1+len(chunk) > maxEventSize:
			expected = append(expected, buf)
			buf = chunk
			cuts++
		default:
			buf += "\n" + chunk
		}
	}
	expected = append(expected, buf)
	require.Greater(t, cuts, 3, "the test must split the first group several times")

	var received []logs.LogEvent
	require.Eventually(t, func() bool {
		for {
			select {
			case evt := <-eventCh:
				received = append(received, evt)
			default:
				// Wait until the last event reaches the end of the written file: counting events alone would stop
				// early if a slow multi-line flush split a group into one extra event.
				return len(received) > 0 && received[len(received)-1].(*LogEvent).Range().EndOffsetInt64() == int64(written)
			}
		}
	}, 10*time.Second, 50*time.Millisecond)

	var messages []string
	var receivedLines []string
	lastEnd := int64(-1)
	for i, evt := range received {
		msg := evt.Message()
		messages = append(messages, msg)
		assert.LessOrEqual(t, len(msg), maxEventSize, "event %d", i)
		receivedLines = append(receivedLines, strings.Split(msg, "\n")...)
		// Offsets never move back. The chunks of a long line from one read share its offset, so they can be equal.
		end := evt.(*LogEvent).Range().EndOffsetInt64()
		assert.GreaterOrEqual(t, end, lastEnd, "event %d", i)
		lastEnd = end
	}
	assert.Equal(t, expected, messages)
	// No line is dropped: the events hold every chunk the tailer delivered, in order.
	assert.Equal(t, chunks, receivedLines)
	// Every event that starts with a continuation line was cut from the event before it.
	assert.True(t, strings.HasPrefix(messages[1], " continuation"))
	assert.Contains(t, messages, " tail of a long line")
	assert.EqualValues(t, written, lastEnd, "the last event ends at the end of the file")

	statKey := fmt.Sprintf("logfile_%s_%s_messages_multiLineSplit", t.Name(), t.Name())
	assert.EqualValues(t, cuts, profiler.Profiler.GetStats()[statKey])
	// The log line is throttled: once for all the cuts.
	assert.Equal(t, 1, strings.Count(logOutput.String(), "so it was split into several log events at line boundaries"))

	require.NoError(t, os.Remove(file.Name()))
}

func TestReopenReleasedStopsOnReplacedFile(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(filename, []byte("first\n"), 0o600))
	tailer, err := tail.TailFile(filename, tail.Config{Follow: true, MustExist: true, Poll: true})
	require.NoError(t, err)
	defer tailer.Stop()
	select {
	case line := <-tailer.Lines:
		assert.Equal(t, "first", line.Text)
		tailer.ReleaseLine(line)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for line")
	}
	ts := &tailerSrc{tailer: tailer}

	tailer.CloseFile()
	ts.reopenReleased()
	assert.False(t, tailer.IsFileClosed())

	tailer.CloseFile()
	require.NoError(t, os.Rename(filename, filename+".1"))
	require.NoError(t, os.WriteFile(filename, []byte("other\n"), 0o600))
	ts.reopenReleased()
	select {
	case _, ok := <-tailer.Lines:
		for ok {
			_, ok = <-tailer.Lines
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tailer kept running after its released file was replaced")
	}
	assert.ErrorContains(t, tailer.Err(), "was replaced")
}

func TestReopenReleasedReplacedFileRemovesState(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(filename, []byte("first\nsecond\n"), 0o600))
	stateDir := t.TempDir()
	stateCfg := state.ManagerConfig{StateFileDir: stateDir, Name: filename, MaxPersistedItems: 10}
	legacyPath := filepath.Join(stateDir, strings.NewReplacer("/", "_", " ", "_", ":", "_").Replace(filepath.ToSlash(filename)))
	require.NoError(t, os.WriteFile(legacyPath, []byte("6\n"+filename+"\n0-6"), state.FileMode))
	m := state.NewFileRangeManager(stateCfg)
	_, err := m.Restore()
	require.NoError(t, err)
	require.FileExists(t, stateCfg.StateFilePath())

	tailer, err := tail.TailFile(filename, tail.Config{Follow: true, MustExist: true, Poll: true})
	require.NoError(t, err)
	defer tailer.Stop()
	select {
	case line := <-tailer.Lines:
		assert.Equal(t, "first", line.Text)
		tailer.ReleaseLine(line)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for line")
	}
	ts := NewTailerSrc("group", "stream", "destination", m, 0, util.InfrequentAccessLogGroupClass, "app.log", tailer,
		false, nil, nil, parseRFC3339Timestamp, nil, constants.DefaultMaxEventSize, 1,
		logscommon.LogBackpressureModeFDRelease)
	defer ts.Stop()

	tailer.CloseFile()
	require.NoError(t, os.Rename(filename, filename+".1"))
	require.NoError(t, os.WriteFile(filename, []byte("other\n"), 0o600))
	ts.reopenReleased()

	assert.Eventually(t, func() bool {
		_, errCurrent := os.Stat(stateCfg.StateFilePath())
		_, errLegacy := os.Stat(legacyPath)
		return os.IsNotExist(errCurrent) && os.IsNotExist(errLegacy)
	}, 5*time.Second, 10*time.Millisecond)
}

func TestReopenReleasedOtherErrorKeepsState(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod cannot make a file unreadable on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can open a file with mode 0")
	}
	filename := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(filename, []byte("first\nsecond\n"), 0o600))
	stateCfg := state.ManagerConfig{StateFileDir: t.TempDir(), Name: filename, MaxPersistedItems: 10}
	require.NoError(t, os.WriteFile(stateCfg.StateFilePath(), []byte("6\n"+filename+"\n0-6"), state.FileMode))
	m := state.NewFileRangeManager(stateCfg)
	restored, err := m.Restore()
	require.NoError(t, err)
	require.Equal(t, uint64(6), restored.Last().EndOffset())

	tailer, err := tail.TailFile(filename, tail.Config{Follow: true, MustExist: true, Poll: true})
	require.NoError(t, err)
	defer tailer.Stop()
	select {
	case line := <-tailer.Lines:
		assert.Equal(t, "first", line.Text)
		tailer.ReleaseLine(line)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for line")
	}
	ts := NewTailerSrc("group", "stream", "destination", m, 0, util.InfrequentAccessLogGroupClass, "app.log", tailer,
		false, nil, nil, parseRFC3339Timestamp, nil, constants.DefaultMaxEventSize, 1,
		logscommon.LogBackpressureModeFDRelease)
	defer ts.Stop()

	tailer.CloseFile()
	require.NoError(t, os.Chmod(filename, 0))
	ts.reopenReleased()

	select {
	case <-tailer.Dead():
	case <-time.After(5 * time.Second):
		t.Fatal("tailer kept running after its released file could not be reopened")
	}
	assert.ErrorContains(t, tailer.Err(), "permission denied")
	select {
	case <-tailer.FileDeletedCh:
		t.Fatal("a file that could not be reopened was reported as deleted")
	default:
	}
	restored, err = state.NewFileRangeManager(stateCfg).Restore()
	require.NoError(t, err)
	assert.Equal(t, uint64(6), restored.Last().EndOffset(), "the state of a file that could not be reopened changed")
}

func TestReopenReleasedReplacedFileDropsOldTail(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(filename, []byte("first\nsecond\n"), 0o600))
	stateCfg := state.ManagerConfig{StateFileDir: t.TempDir(), Name: filename, MaxPersistedItems: 10}
	tailer, err := tail.TailFile(filename, tail.Config{Follow: true, MustExist: true, Poll: true})
	require.NoError(t, err)
	defer tailer.Stop()
	select {
	case line := <-tailer.Lines:
		assert.Equal(t, "first", line.Text)
		tailer.ReleaseLine(line)
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for line")
	}
	ts := NewTailerSrc("group", "stream", "destination", state.NewFileRangeManager(stateCfg), 0,
		util.InfrequentAccessLogGroupClass, "app.log", tailer, false, nil, nil, parseRFC3339Timestamp, nil,
		constants.DefaultMaxEventSize, 1, logscommon.LogBackpressureModeFDRelease)
	defer ts.Stop()

	tailer.CloseFile()
	f, err := os.OpenFile(filename, os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString("third\n")
	require.NoError(t, err)
	require.NoError(t, f.Close())
	require.NoError(t, os.Rename(filename, filename+".1"))
	require.NoError(t, os.WriteFile(filename, []byte("other\n"), 0o600))
	ts.reopenReleased()

	select {
	case <-tailer.Dead():
	case <-time.After(5 * time.Second):
		t.Fatal("tailer kept running after its released file was replaced")
	}
	var rest []string
	for line := range tailer.Lines {
		rest = append(rest, line.Text)
	}
	assert.Empty(t, rest, "second was being sent and third was written after the release")
}
