// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package logfile

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"

	"github.com/aws/amazon-cloudwatch-agent/internal/state"
	"github.com/aws/amazon-cloudwatch-agent/internal/state/statetest"
	"github.com/aws/amazon-cloudwatch-agent/logs"
)

const (
	rawLogLine     = "raw_log_line"
	stringDateType = "string"
)

type TestLogger struct {
	t *testing.T
}

func (tl TestLogger) Errorf(format string, args ...interface{}) {
	tl.t.Errorf(format, args...)
}
func (tl TestLogger) Error(args ...interface{}) {
	tl.t.Error(args...)
}
func (tl TestLogger) Debugf(format string, args ...interface{}) { log.Printf(format, args...) }
func (tl TestLogger) Debug(args ...interface{})                 { log.Println(args...) }
func (tl TestLogger) Warnf(format string, args ...interface{})  { log.Printf(format, args...) }
func (tl TestLogger) Warn(args ...interface{})                  { log.Println(args...) }
func (tl TestLogger) Infof(format string, args ...interface{})  { log.Printf(format, args...) }
func (tl TestLogger) Info(args ...interface{})                  { log.Println(args...) }

func TestLogs(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	logEntryString := "cpu,mytag=foo usage_idle=100"
	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())

	if err != nil {
		t.Fatalf("Failed to create temp file: %v", err)
	}
	require.NoError(t, err)

	_, err = tmpfile.WriteString(logEntryString + "\n")
	require.NoError(t, err)

	tt := NewLogFile()
	tt.Log = TestLogger{t}
	filename := tmpfile.Name()
	tt.FileConfig = []FileConfig{{FilePath: filename, FromBeginning: true, ServiceName: "test-service-name", Environment: "ec2:test-environment"}}
	tt.FileConfig[0].init()
	tt.started = true

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when only 1 should be available", len(lsrcs))
	}

	done := make(chan struct{})
	lsrc := lsrcs[0]
	lsrc.SetOutput(func(e logs.LogEvent) {
		if e == nil {
			return
		}
		if e.Message() != logEntryString {
			t.Errorf("Log entry string does not match:\nExpect: %v\nFound : %v", logEntryString, e.Message())
		}
		if !e.Time().IsZero() {
			t.Errorf("Log entry should be zero time when no timestamp regex is configured")
		}
		close(done)
	})

	<-done

	lsrc.Stop()
	tt.Stop()
}

func TestLogsEncoding(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	//2 * rune_len when it is coded in gbk encoding.
	logEntryString := "测试"
	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)

	writer := transform.NewWriter(tmpfile, simplifiedchinese.GBK.NewEncoder())
	_, err = writer.Write([]byte(logEntryString + "\n"))
	require.NoError(t, err)

	tt := NewLogFile()
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: tmpfile.Name(), Encoding: "gbk", FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when only 1 should be available", len(lsrcs))
	}

	done := make(chan struct{})
	lsrc := lsrcs[0]
	lsrc.SetOutput(func(e logs.LogEvent) {
		if e == nil {
			return
		}
		if e.Message() != logEntryString {
			t.Errorf("Log entry string does not match:\nExpect: %v\nFound : %v", logEntryString, e.Message())
		}
		close(done)
	})

	<-done

	lsrc.Stop()
	tt.Stop()
}

func TestLogsEncodingUtf16(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	f, err := createTempFile("", "")
	require.NoError(t, err)
	defer os.Remove(f.Name())
	inputBytesArray := []byte{
		// 'A' 00, 'B' 00, '\n' 00
		'\u0061', '\u0000', '\u0062', '\u0000', '\u000a', '\u0000',
		// '\n' 00
		'\u000a', '\u0000',
		// '\r' 00, '\n' 00
		'\u000d', '\u0000', '\u000a', '\u0000',
		// 'C' 00 '\r' 00, '\n' 00
		'\u0063', '\u0000', '\u000d', '\u0000', '\u000a', '\u0000',
		// D 00 '\r' 00 0a 66 '\n' 00
		'\u0064', '\u0000', '\u000d', '\u0000', '\u000a', '\u0066', '\u000a', '\u0000'}
	f.Write(inputBytesArray)
	f.Sync()

	tt := NewLogFile()
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: f.Name(), Encoding: "utf-16le", FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when only 1 should be available", len(lsrcs))
	}

	evts := make(chan logs.LogEvent)
	lsrc := lsrcs[0]
	lsrc.SetOutput(func(e logs.LogEvent) {
		evts <- e
	})

	expected := []string{"ab\n\n", "c", "d\r昊"}
	for _, expect := range expected {
		e := <-evts
		if e != nil && e.Message() != expect {
			t.Errorf("Log message does not match expectation, expect %q but found %q", expect, e.Message())
		}
	}

	lsrc.Stop()
	tt.Stop()

}

func TestCompressedFile(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	filepath := "/tmp/logfile.log"
	compressed := isCompressedFile(filepath)
	assert.False(t, compressed, "This should not be a compressed file.")
	filepath = "/tmp/logfile.log.gz"
	compressed = isCompressedFile(filepath)
	assert.True(t, compressed, "This should be a compressed file.")
}

func TestCompressedFileBuiltInSuffixes(t *testing.T) {
	for _, suffix := range []string{".tar", ".zst", ".gz", ".zip", ".bz2", ".rar"} {
		assert.True(t, isCompressedFile("/tmp/logfile.log"+suffix), suffix)
	}
	for _, name := range []string{"/tmp/logfile.log", "/tmp/logfile.log.GZ", "/tmp/logfile.gz.log", "/tmp/logfile"} {
		assert.False(t, isCompressedFile(name), name)
	}
}

func TestRegisterCompressedSuffix(t *testing.T) {
	t.Cleanup(func() {
		delete(compressedSuffixes, ".foo")
		delete(compressedSuffixes, ".bar")
	})

	assert.False(t, isCompressedFile("/tmp/logfile.log.foo"))
	RegisterCompressedSuffix(".foo")
	assert.True(t, isCompressedFile("/tmp/logfile.log.foo"))
	assert.True(t, isCompressedFile("/tmp/logfile.2024-01-01-00.foo"))
	assert.True(t, isCompressedFile("/tmp/logfile.2024-01-01-00.baz.foo"))
	assert.False(t, isCompressedFile("/tmp/logfile.log.baz"))
	assert.True(t, isCompressedFile("/tmp/logfile.log.gz"))

	RegisterCompressedSuffix(".BAR")
	assert.True(t, isCompressedFile("/tmp/logfile.log.bar"))
}

func TestRegisterCompressedSuffixInvalid(t *testing.T) {
	n := len(compressedSuffixes)
	for _, suffix := range []string{"", ".", "foo", "FOO", ".baz.foo", "a/b", ".a/b", "foo."} {
		assert.Panics(t, func() { RegisterCompressedSuffix(suffix) }, suffix)
	}
	assert.Len(t, compressedSuffixes, n)
}

func TestMultipleFilesForSameConfig(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond

	// Use a unique prefix to avoid matching other temp files
	uniquePrefix := fmt.Sprintf("TestMultipleFiles_%d_", time.Now().UnixNano())

	tmpfile1, err := createTempFile("", uniquePrefix+"tmp1_")
	defer os.Remove(tmpfile1.Name())
	require.NoError(t, err)

	_, err = tmpfile1.WriteString("1\n")
	require.NoError(t, err)
	tmpfile1.Sync() // Ensure file is flushed to disk
	tmpfile1.Close()

	//make file stat reflect the diff of file ModTime
	time.Sleep(time.Second * 2)

	tmpfile2, err := createTempFile("", uniquePrefix+"tmp2_")
	defer os.Remove(tmpfile2.Name())
	require.NoError(t, err)

	_, err = tmpfile2.WriteString("2\n")
	require.NoError(t, err)
	tmpfile2.Sync() // Ensure file is flushed to disk
	tmpfile2.Close()

	logGroupName := "SomeLogGroupName"
	tt := NewLogFile()
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{
		FilePath:      filepath.Dir(tmpfile1.Name()) + string(filepath.Separator) + uniquePrefix + "*",
		FromBeginning: true,
		LogGroupName:  logGroupName,
	}}
	tt.FileConfig[0].init()
	tt.started = true

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	evts := make(chan logs.LogEvent)
	lsrc := lsrcs[0]
	if lsrc.Group() != logGroupName {
		t.Errorf("Wrong LogGroupName is set for log src, expecting %v, but received %v", logGroupName, lsrc.Group())
	}
	lsrc.SetOutput(func(e logs.LogEvent) {
		evts <- e
	})

	e := <-evts
	expect := "2"
	if e.Message() != expect {
		t.Errorf("Log message does not match expectation, expect %q but found %q", expect, e.Message())
	}

	lsrc.Stop()
	tt.Stop()
}

func TestLogsMultilineEvent(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	logEntryString := "multiline begin1\n append line1\nmultiline begin2\n append line2"
	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)

	_, err = tmpfile.WriteString(logEntryString + "\n")
	require.NoError(t, err)

	tt := NewLogFile()
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: tmpfile.Name(), FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	lsrc := lsrcs[0]
	evts := make(chan logs.LogEvent)
	lsrc.SetOutput(func(e logs.LogEvent) {
		evts <- e
	})

	e1 := "multiline begin1\n append line1"
	e2 := "multiline begin2\n append line2"

	e := <-evts
	if e.Message() != e1 {
		t.Errorf("Wrong multiline log found: \n%v\nExpecting:\n%v\n", e.Message(), e1)
	}

	e = <-evts
	if e.Message() != e2 {
		t.Errorf("Wrong multiline log found: \n%v\nExpecting:\n%v\n", e.Message(), e2)
	}

	lsrc.Stop()
	tt.Stop()
}

// When file is removed, the related tail routing should exit
func TestLogsFileRemove(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	logEntryString := "anything"
	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)

	_, err = tmpfile.WriteString(logEntryString + "\n")
	require.NoError(t, err)

	tt := NewLogFile()
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: tmpfile.Name(), FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	ts := lsrcs[0].(*tailerSrc)
	ts.outputFn = func(e logs.LogEvent) {}

	go func() {
		time.Sleep(500 * time.Millisecond)
		if err := os.Remove(tmpfile.Name()); err != nil {
			t.Errorf("Failed to remove tmp file '%v': %v", tmpfile.Name(), err)
		}
	}()

	stopped := make(chan struct{})
	go func() {
		ts.runTail()
		close(stopped)
	}()

	select {
	case <-time.After(1 * time.Second):
		t.Errorf("tailerSrc should have stopped after tile is removed")
	case <-stopped:
	}

	tt.Stop()
}

func setupLogFileForTest(t *testing.T, monitorPath string) *LogFile {
	logFile := NewLogFile()
	logFile.Log = TestLogger{t}
	t.Logf("create LogFile with FilePath = %s", monitorPath)
	logFile.FileConfig = []FileConfig{{
		FilePath:      monitorPath,
		FromBeginning: true,
		AutoRemoval:   true,
	}}
	logFile.FileConfig[0].init()
	logFile.started = true
	return logFile
}

func makeTempFile(t *testing.T, prefix string) *os.File {
	file, err := createTempFile("", prefix)
	t.Logf("Created temp file, %s\n", file.Name())
	require.NoError(t, err)
	return file
}

// getLogSrc returns a LogSrc from the given LogFile, and the channel for output.
// Verifies 1 and only 1 LogSrc is discovered.
func getLogSrc(t *testing.T, logFile *LogFile) (*logs.LogSrc, chan logs.LogEvent) {
	// Verify FindLogSrc discovers exactly one source. (No wall-clock latency
	// assertion here: FindLogSrc runs synchronously and is fast, but this helper
	// is also called from a goroutine that runs while another writes 1M lines, so
	// a timing bound would measure runner contention, not FindLogSrc. A genuine
	// block/hang is caught by the package test timeout.)
	logSources := logFile.FindLogSrc()
	require.Equal(t, 1, len(logSources), "FindLogSrc() expected 1, got %d", len(logSources))
	logSource := logSources[0]
	evts := make(chan logs.LogEvent)
	logSource.SetOutput(func(e logs.LogEvent) {
		if e != nil {
			evts <- e
		}
	})
	return &logSource, evts
}

func writeLines(t *testing.T, file *os.File, numLines int, msg string) {
	t.Logf("start writing, %s", file.Name())
	for i := 0; i < numLines; i++ {
		_, err := file.WriteString(msg + "\n")
		require.NoError(t, err)
	}
	t.Logf("stop writing, %s", file.Name())
}

// createWriteRead creates a temp file, writes to it, then verifies events
// are received. If isParent is true, then spawn a 2nd goroutine for createWriteRead.
// Closes "done" when complete to let caller know it was successful.
func createWriteRead(t *testing.T, prefix string, logFile *LogFile, done chan bool, isParent bool) {
	// Let caller know when the goroutine is done.
	defer close(done)
	// done2 is only passed to child if this is the parent.
	done2 := make(chan bool)
	file := makeTempFile(t, prefix)
	logSrc, evts := getLogSrc(t, logFile)
	defer (*logSrc).Stop()
	defer close(evts)
	// Choose a large enough number of lines so that even high-spec hosts will not
	// complete receiving logEvents before the 2nd createWriteRead() goroutine begins.
	const numLines int = 1000000
	const msg string = "this is the best log line ever written to a file"
	writeLines(t, file, numLines, msg)
	file.Close()
	t.Log("Verify every line written to the temp file is received.")
	for i := 0; i < numLines; i++ {
		logEvent := <-evts
		require.Equal(t, msg, logEvent.Message())
		if isParent && i == numLines/2 {
			// Halfway through start child goroutine to create another temp file.
			go createWriteRead(t, prefix, logFile, done2, false)
		}
	}
	// Only wait for child if it was spawned
	if isParent {
		t.Log("Verify child completed.")
		select {
		case <-done2:
			t.Log("Child completed before timeout (as expected)")
		case <-time.After(time.Second * 20):
			require.Fail(t, "timeout waiting for child")
		}
		t.Log("Verify 1st temp file was auto deleted.")
		// Deletion happens asynchronously once the old file is read to EOF, so poll
		// for it rather than checking once. Use os.Stat, not os.Open: on Windows an
		// open handle lacks FILE_SHARE_DELETE, so it would make the one-shot
		// os.Remove in tailerSrc.cleanUp fail and the file would never be deleted.
		require.Eventually(t, func() bool {
			_, err := os.Stat(file.Name())
			return errors.Is(err, fs.ErrNotExist)
		}, 10*time.Second, 50*time.Millisecond, "1st temp file should be auto-deleted after being read to EOF")
	}
}

// TestLogsFileAutoRemoval verifies when a new file matching the configured
// FilePath is discovered, the old file will be automatically deleted ONLY after
// being read to the end-of-file. Also verifies the new log file is discovered
// before finishing the old file.
func TestLogsFileAutoRemoval(t *testing.T) {
	// Override global in tailersrc.go.
	multilineWaitPeriod = 10 * time.Millisecond
	prefix := "TestLogsFileAutoRemoval*"
	f1 := makeTempFile(t, prefix)
	f1.Close()
	os.Remove(f1.Name())
	// Create the LogFile.
	fileDirectoryPath := filepath.Dir(f1.Name())
	monitorPath := filepath.Join(fileDirectoryPath, prefix)
	logFile := setupLogFileForTest(t, monitorPath)
	defer logFile.Stop()

	done := make(chan bool)
	createWriteRead(t, prefix, logFile, done, true)
	t.Log("Verify 1st tmp file created and discovered.")
	select {
	case <-done:
		t.Log("Parent completed before timeout (as expected)")
	case <-time.After(time.Second * 10):
		require.Fail(t, "timeout waiting for 2nd temp file.")
	}
	// Cleanup
	files, _ := filepath.Glob(monitorPath)
	for _, f := range files {
		t.Logf("cleanup, %s", f)
		os.Remove(f)
	}
}

func TestLogsTimestampAsMultilineStarter(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	logEntryString := `15:04:05 18 Nov 2 multiline starter is in beginning
append line
multiline starter is not in beginning 15:04:06 18 Nov 2
append line`
	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)

	_, err = tmpfile.WriteString(logEntryString + "\n")
	require.NoError(t, err)

	tt := NewLogFile()
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{
		FilePath:              tmpfile.Name(),
		FromBeginning:         true,
		TimestampRegex:        "(\\d{2}:\\d{2}:\\d{2} \\d{2} \\w{3} \\s{0,1}\\d{1,2})",
		TimestampLayout:       []string{"15:04:05 06 Jan 2"},
		MultiLineStartPattern: "{timestamp_regex}",
		Timezone:              time.UTC.String(),
	}}
	tt.FileConfig[0].init()
	tt.started = true

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	lsrc := lsrcs[0]
	evts := make(chan logs.LogEvent)
	lsrc.SetOutput(func(e logs.LogEvent) {
		evts <- e
	})

	e1 := "15:04:05 18 Nov 2 multiline starter is in beginning\nappend line"
	et1 := time.Unix(1541171045, 0)
	e2 := "multiline starter is not in beginning 15:04:06 18 Nov 2\nappend line"
	et2 := time.Unix(1541171046, 0)

	e := <-evts
	if e.Message() != e1 && e.Time() != et1 {
		t.Errorf("Wrong multiline first log found: \n%v (%v)\nExpecting:\n%v (%v)\n", e.Message(), e.Time(), e1, et1)
	}

	e = <-evts
	if e.Message() != e2 && e.Time() != et2 {
		t.Errorf("Wrong multiline second log found: \n%v (%v)\nExpecting:\n%v (%v)\n", e.Message(), e.Time(), e2, et2)
	}

	lsrc.Stop()
	tt.Stop()
}

func TestLogsMultilineTimeout(t *testing.T) {
	// multline line starter as [^/s]
	logEntryString1 := `multiline begin
 append line
 append line`
	logEntryString2 := " append line"

	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)

	tt := NewLogFile()
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: tmpfile.Name(), FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	lsrc := lsrcs[0]
	evts := make(chan logs.LogEvent)
	lsrc.SetOutput(func(e logs.LogEvent) {
		evts <- e
	})

	go func() {
		_, err = tmpfile.WriteString(logEntryString1 + "\n")
		require.NoError(t, err)

		// sleep 5 second for multiline timeout
		time.Sleep(5 * time.Second)
		_, err = tmpfile.WriteString(logEntryString2 + "\n")
		require.NoError(t, err)
	}()

	e := <-evts
	if e.Message() != logEntryString1 {
		t.Errorf("Wrong multiline log found: \n%v\nExpecting:\n%v\n", e.Message(), logEntryString1)
	}

	e = <-evts
	if e.Message() != logEntryString2 {
		t.Errorf("Wrong multiline log found: \n% x\nExpecting:\n% x\n", e.Message(), logEntryString2)
	}

	lsrc.Stop()
	tt.Stop()
}

func TestLogsFileTruncate(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	lineBeforeFileTruncate := "lineBeforeFileTruncate"
	lineAfterFileTruncate := "afterTruncate"

	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)

	tt := NewLogFile()
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: tmpfile.Name(), FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	lsrc := lsrcs[0]
	ts, ok := lsrc.(*tailerSrc)
	assert.True(t, ok)
	sink := statetest.NewFileManagerSink(ts.stateManager)
	ts.stateManager = sink

	evts := make(chan logs.LogEvent)
	lsrc.SetOutput(func(e logs.LogEvent) {
		if e != nil {
			e.Done()
			evts <- e
		}
	})

	go func() {
		_, err = tmpfile.WriteString(lineBeforeFileTruncate + "\n")
		require.NoError(t, err)
		time.Sleep(1 * time.Second)

		// Truncate the file
		err = os.Truncate(tmpfile.Name(), 0)
		tmpfile, err = os.OpenFile(tmpfile.Name(), os.O_RDWR, 0600)
		require.NoError(t, err)
		_, err = tmpfile.WriteString(lineAfterFileTruncate + "\n")
		require.NoError(t, err)

	}()

	e := <-evts
	if e.Message() != lineBeforeFileTruncate {
		t.Errorf("Wrong log found before truncate: \n%v\nExpecting:\n%v\n", e.Message(), lineBeforeFileTruncate)
	}

	e = <-evts
	if e.Message() != lineAfterFileTruncate {
		t.Errorf("Wrong log found after truncate: \n% x\nExpecting:\n% x\n", e.Message(), lineAfterFileTruncate)
	}

	lsrc.Stop()
	tt.Stop()

	got := sink.GetSink()
	assert.Len(t, got, 2)
	assert.EqualValues(t, 0, got[0].SequenceNumber())
	assert.EqualValues(t, 1, got.Last().SequenceNumber())
}

func TestLogsFileTruncateRestart(t *testing.T) {
	logEntryString := "postTruncateRestart"
	multilineWaitPeriod = 10 * time.Millisecond

	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)

	stateDir, err := os.MkdirTemp("", "state")
	require.NoError(t, err)
	defer os.Remove(stateDir)

	stateFileName := state.FilePath(stateDir, tmpfile.Name())
	stateFile, err := os.OpenFile(stateFileName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	require.NoError(t, err)
	defer os.Remove(stateFileName)

	_, err = stateFile.WriteString("1000")
	require.NoError(t, err)

	_, err = tmpfile.WriteString(logEntryString + "\n")
	require.NoError(t, err)

	tt := NewLogFile()
	tt.FileStateFolder = stateDir
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: tmpfile.Name(), FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	lsrc := lsrcs[0]
	ts, ok := lsrc.(*tailerSrc)
	assert.True(t, ok)
	sink := statetest.NewFileManagerSink(ts.stateManager)
	ts.stateManager = sink

	evts := make(chan logs.LogEvent)
	lsrc.SetOutput(func(e logs.LogEvent) {
		if e != nil {
			e.Done()
			evts <- e
		}
	})

	e := <-evts
	if e.Message() != logEntryString {
		t.Errorf("Wrong log found after offset: \n%v\nExpecting:\n%v\n", e.Message(), logEntryString)
	}

	lsrc.Stop()
	tt.Stop()

	got := sink.GetSink()
	assert.Len(t, got, 1)
	assert.EqualValues(t, 1, got.Last().SequenceNumber())
}

func TestLogsFileWithOffset(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	logEntryString := "xxxxxxxxxxContentAfterOffset"

	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)

	stateDir, err := os.MkdirTemp("", "state")
	require.NoError(t, err)
	defer os.Remove(stateDir)

	stateFileName := state.FilePath(stateDir, tmpfile.Name())
	stateFile, err := os.OpenFile(stateFileName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	require.NoError(t, err)
	_, err = stateFile.WriteString("10")
	defer os.Remove(stateFileName)

	_, err = tmpfile.WriteString(logEntryString + "\n")
	require.NoError(t, err)

	tt := NewLogFile()
	tt.FileStateFolder = stateDir
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: tmpfile.Name(), FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	lsrc := lsrcs[0]
	evts := make(chan logs.LogEvent)
	lsrc.SetOutput(func(e logs.LogEvent) {
		evts <- e
	})

	e := <-evts
	el := "ContentAfterOffset"
	if e.Message() != el {
		t.Errorf("Wrong log found after offset: \n%v\nExpecting:\n%v\n", e.Message(), el)
	}

	lsrc.Stop()
	tt.Stop()

}

func TestLogsFileWithRangeNoGaps(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	logEntryString := "aaaaa\nContent\nbbbbb\nRange\n"

	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)

	stateDir, err := os.MkdirTemp("", "state")
	require.NoError(t, err)
	defer os.Remove(stateDir)

	stateFileName := state.FilePath(stateDir, tmpfile.Name())
	stateFile, err := os.OpenFile(stateFileName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	require.NoError(t, err)
	// The ranges here are to mimic log lines that have already been sent
	stateFile.WriteString("19\ntest\n0-19")
	defer os.Remove(stateFileName)

	_, err = tmpfile.WriteString(logEntryString)
	require.NoError(t, err)

	tt := NewLogFile()
	tt.FileStateFolder = stateDir
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: tmpfile.Name(), FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true
	tt.MaxPersistState = 2

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	lsrc := lsrcs[0]
	evts := make(chan logs.LogEvent)
	lsrc.SetOutput(func(e logs.LogEvent) {
		evts <- e
	})

	e := <-evts
	el := "Range"
	if e.Message() != el {
		t.Errorf("Wrong log found after offset: \n%v\nExpecting:\n%v\n", e.Message(), el)
	}

	lsrc.Stop()
	tt.Stop()

}

func TestLogsFileWithRangeGaps(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	logEntryString := "aaaaa\nContent\nbbbbb\nRange\n"

	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)

	stateDir, err := os.MkdirTemp("", "state")
	require.NoError(t, err)
	defer os.Remove(stateDir)

	stateFileName := state.FilePath(stateDir, tmpfile.Name())
	stateFile, err := os.OpenFile(stateFileName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	require.NoError(t, err)
	// The ranges here are to mimic log lines that have already been sent
	stateFile.WriteString("19\ntest\n0-6,14-19")
	defer os.Remove(stateFileName)

	_, err = tmpfile.WriteString(logEntryString)
	require.NoError(t, err)

	tt := NewLogFile()
	tt.FileStateFolder = stateDir
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: tmpfile.Name(), FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true
	tt.MaxPersistState = 2

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	lsrc := lsrcs[0]
	evts := make(chan logs.LogEvent)
	lsrc.SetOutput(func(e logs.LogEvent) {
		evts <- e
	})

	// Collect both events (order may vary due to gap processing)
	var events []logs.LogEvent
	events = append(events, <-evts)
	events = append(events, <-evts)

	// Verify we got the expected messages regardless of order
	expectedMessages := map[string]bool{"Content\n": false, "Range": false}
	for _, e := range events {
		msg := e.Message()
		if _, exists := expectedMessages[msg]; exists {
			expectedMessages[msg] = true
		} else {
			t.Errorf("Unexpected log message: %v", msg)
		}
	}

	// Check that all expected messages were received
	for msg, received := range expectedMessages {
		if !received {
			t.Errorf("Expected message not received: %v", msg)
		}
	}

	lsrc.Stop()
	tt.Stop()

}

func TestLogsFileWithEOFRangeGaps(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	logEntryString := "aaaaa\nContent\nbbbbb\nRange\n"

	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)

	stateDir, err := os.MkdirTemp("", "state")
	require.NoError(t, err)
	defer os.Remove(stateDir)

	stateFileName := state.FilePath(stateDir, tmpfile.Name())
	stateFile, err := os.OpenFile(stateFileName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	require.NoError(t, err)
	// The ranges here are to mimic log lines that have already been sent
	// along with an invalid range
	stateFile.WriteString("200\ntest\n0-6,100-200")
	defer os.Remove(stateFileName)

	_, err = tmpfile.WriteString(logEntryString)
	require.NoError(t, err)

	tt := NewLogFile()
	tt.FileStateFolder = stateDir
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: tmpfile.Name(), FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true
	tt.MaxPersistState = 2

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	lsrc := lsrcs[0]
	evts := make(chan logs.LogEvent)
	lsrc.SetOutput(func(e logs.LogEvent) {
		evts <- e
	})

	// Collect all three events (order may vary due to gap processing)
	var events []logs.LogEvent
	events = append(events, <-evts)
	events = append(events, <-evts)
	events = append(events, <-evts)

	// Verify we got the expected messages regardless of order
	expectedMessages := map[string]bool{"Content": false, "bbbbb": false, "Range": false}
	for _, e := range events {
		msg := e.Message()
		if _, exists := expectedMessages[msg]; exists {
			expectedMessages[msg] = true
		} else {
			t.Errorf("Unexpected log message: %v", msg)
		}
	}

	// Check that all expected messages were received
	for msg, received := range expectedMessages {
		if !received {
			t.Errorf("Expected message not received: %v", msg)
		}
	}

	lsrc.Stop()
	tt.Stop()

}

func TestLogsFileWithInvalidOffset(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	logEntryString := "xxxxxxxxxxContentAfterOffset"

	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)

	stateDir, err := os.MkdirTemp("", "state")
	require.NoError(t, err)
	defer os.Remove(stateDir)

	stateFileName := state.FilePath(stateDir, tmpfile.Name())
	stateFile, err := os.OpenFile(stateFileName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	require.NoError(t, err)
	_, err = stateFile.WriteString("100")
	defer os.Remove(stateFileName)

	_, err = tmpfile.WriteString(logEntryString + "\n")
	require.NoError(t, err)

	tt := NewLogFile()
	tt.FileStateFolder = stateDir
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: tmpfile.Name(), FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true
	tt.MaxPersistState = 2

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	lsrc := lsrcs[0]
	evts := make(chan logs.LogEvent)
	lsrc.SetOutput(func(e logs.LogEvent) {
		evts <- e
	})

	e := <-evts
	if e.Message() != logEntryString {
		t.Errorf("Wrong log found after offset: \n%v\nExpecting:\n%v\n", e.Message(), logEntryString)
	}

	lsrc.Stop()
	tt.Stop()
}

// TestLogsFileRecreate verifies that if a LogSrc matching a LogConfig is detected,
// We only receive log lines beginning at the offset specified in the corresponding state-file.
// And if the file happens to get deleted and recreated we expect to receive log lines
// from the beginning of the file. See https://github.com/aws/amazon-cloudwatch-agent/issues/447
func TestLogsFileRecreate(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond

	logEntryString := "xxxxxxxxxxContentAfterOffset"
	expectedContent := "ContentAfterOffset"

	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)
	_, err = tmpfile.WriteString(logEntryString + "\n")
	require.NoError(t, err)

	stateDir, err := os.MkdirTemp("", "state")
	require.NoError(t, err)
	defer os.Remove(stateDir)

	stateFileName := state.FilePath(stateDir, tmpfile.Name())
	stateFile, err := os.OpenFile(stateFileName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0644)
	require.NoError(t, err)
	_, err = stateFile.WriteString("10")
	require.NoError(t, err)
	err = stateFile.Close()
	require.NoError(t, err)
	defer os.Remove(stateFileName)

	tt := NewLogFile()
	tt.FileStateFolder = stateDir
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: tmpfile.Name(), FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	lsrc := lsrcs[0]
	evts := make(chan logs.LogEvent)
	lsrc.SetOutput(func(e logs.LogEvent) {
		if e != nil {
			evts <- e
		}
	})

	go func() {
		time.Sleep(1 * time.Second)

		// recreate file
		err = os.Remove(tmpfile.Name())
		require.NoError(t, err)
		require.NoError(t, tmpfile.Close())
		// 100 ms between deleting and recreating is enough on Linux and MacOS, but not Windows.
		time.Sleep(time.Second * 1)
		tmpfile, err = os.OpenFile(tmpfile.Name(), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		require.NoError(t, err)

		_, err = tmpfile.WriteString(logEntryString + "\n")
		require.NoError(t, err)

	}()

	e := <-evts
	if e.Message() != expectedContent {
		t.Errorf("Wrong log found before file replacement: \n%v\nExpecting:\n%v\n", e.Message(), expectedContent)
	}
	defer lsrc.Stop()

	// Waiting 10 seconds for the recreated temp file to be detected is plenty sufficient on any OS.
	for start := time.Now(); time.Since(start) < 10*time.Second; {
		lsrcs = tt.FindLogSrc()
		if len(lsrcs) > 0 {
			break
		}
		time.Sleep(1 * time.Second)
	}
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}
	lsrc = lsrcs[0]
	lsrc.SetOutput(func(e logs.LogEvent) {
		if e != nil {
			evts <- e
		}
	})

	// after the file gets deleted, the state file should be deleted too, so
	// the tailer should start from the beginning.
	e = <-evts
	if e.Message() != logEntryString {
		t.Errorf("Wrong log found after file replacement: \n% x\nExpecting:\n% x\n", e.Message(), logEntryString)
	}

	lsrc.Stop()
	tt.Stop()
}

func TestLogsPartialLineReading(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	logEntryPartialLine := "hello "
	logEntryComplish := " world"

	tmpfile, err := createTempFile("", "")
	defer os.Remove(tmpfile.Name())
	require.NoError(t, err)

	tt := NewLogFile()
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{FilePath: tmpfile.Name(), FromBeginning: true}}
	tt.FileConfig[0].init()
	tt.started = true

	lsrcs := tt.FindLogSrc()
	if len(lsrcs) != 1 {
		t.Fatalf("%v log src was returned when 1 should be available", len(lsrcs))
	}

	lsrc := lsrcs[0]
	evts := make(chan logs.LogEvent)
	lsrc.SetOutput(func(e logs.LogEvent) {
		evts <- e
	})

	go func() {
		// Write partial line
		_, err = tmpfile.WriteString(logEntryPartialLine)
		require.NoError(t, err)

		time.Sleep(1 * time.Second)

		// complete the line now
		_, err = tmpfile.WriteString(logEntryComplish + "\n")
		require.NoError(t, err)
	}()

	e := <-evts
	if e.Message() != logEntryPartialLine+logEntryComplish {
		t.Errorf("Wrong log found : \n%v\nExpecting:\n%v\n", e.Message(), logEntryPartialLine+logEntryComplish)
	}

	lsrc.Stop()
	tt.Stop()
}

func TestLogFileMultiLogsReading(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	logEntryString := "This is from Agent log"
	dir, e := os.MkdirTemp("", "test")
	require.NoError(t, e)
	defer os.Remove(dir)
	agentLog, err := createTempFile(dir, "test_agent.log")
	defer os.Remove(agentLog.Name())
	require.NoError(t, err)

	_, err = agentLog.WriteString(logEntryString + "\n")
	require.NoError(t, err)
	os.Remove(os.TempDir() + string(os.PathListSeparator) + "test_service.log*")
	serviceLog, err := createTempFile(dir, "test_service.log")
	defer os.Remove(serviceLog.Name())
	require.NoError(t, err)

	logEntryString = "This is from Service log"
	_, err = serviceLog.WriteString(logEntryString + "\n")
	require.NoError(t, err)

	tt := NewLogFile()
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{
		FilePath:         filepath.Dir(agentLog.Name()) + string(filepath.Separator) + "test_*",
		FromBeginning:    true,
		PublishMultiLogs: true,
	}}
	tt.FileConfig[0].init()
	tt.started = true

	var wg sync.WaitGroup
	lsrcs := tt.FindLogSrc()
	for _, lsrc := range lsrcs {
		wg.Add(1)
		switch lsrc.Group() {
		case generateLogGroupName(agentLog.Name()):
			lsrc.SetOutput(func(e logs.LogEvent) {
				if e != nil {
					if e.Message() != "This is from Agent log" {
						t.Errorf("Wrong agent log found : \n%v", e.Message())
					}
					wg.Done()
				}
			})
		case generateLogGroupName(serviceLog.Name()):
			lsrc.SetOutput(func(e logs.LogEvent) {
				if e != nil {
					if e.Message() != "This is from Service log" {
						t.Errorf("Wrong service log found : \n%v", e.Message())
					}
					wg.Done()
				}
			})
		default:
			t.Errorf("Invalid log group name %v found from logsrc", lsrc.Group())
		}
		defer lsrc.Stop()
	}
	wg.Wait()
	tt.Stop()
}

func TestLogFileMultiLogsReadingAddingFile(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	logEntryString := "This is from Agent log"
	dir, e := os.MkdirTemp("", "test")
	require.NoError(t, e)
	defer os.Remove(dir)

	agentLog, err := createTempFile(dir, "test_agent.log")
	defer os.Remove(agentLog.Name())
	require.NoError(t, err)

	tt := NewLogFile()
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{
		FilePath:         filepath.Dir(agentLog.Name()) + string(filepath.Separator) + "test_*",
		FromBeginning:    true,
		PublishMultiLogs: true,
	}}
	tt.FileConfig[0].init()
	tt.started = true

	var serviceLog *os.File
	defer func() {
		if serviceLog != nil {
			os.Remove(serviceLog.Name())
		}
	}()
	go func() {
		_, err := agentLog.WriteString(logEntryString + "\n")
		require.NoError(t, err)

		time.Sleep(2 * time.Second)

		serviceLog, err = createTempFile(dir, "test_service.log")
		require.NoError(t, err)

		logEntryString = "This is from Service log"
		_, err = serviceLog.WriteString(logEntryString + "\n")
		require.NoError(t, err)
	}()

	var wg sync.WaitGroup
	c := 0
	for c < 2 {
		lsrcs := tt.FindLogSrc()
		for _, lsrc := range lsrcs {
			wg.Add(1)
			switch lsrc.Group() {
			case generateLogGroupName(agentLog.Name()):
				lsrc.SetOutput(func(e logs.LogEvent) {
					if e != nil {
						if e.Message() != "This is from Agent log" {
							t.Errorf("Wrong agent log found : \n%v", e.Message())
						}
						wg.Done()
					}
				})
			default:
				lsrc.SetOutput(func(e logs.LogEvent) {
					if e != nil {
						if e.Message() != "This is from Service log" {
							t.Errorf("Wrong service log found : \n%v", e.Message())
						}
						wg.Done()
					}
				})
			}
			defer lsrc.Stop()
			c++
		}
		time.Sleep(1 * time.Second)
	}
	wg.Wait()
	tt.Stop()
}

func TestLogFileMultiLogsReadingWithBlacklist(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	logEntryString := "This is from Agent log"

	agentLog, err := createTempFile("", "test_agent.log")
	defer os.Remove(agentLog.Name())
	require.NoError(t, err)

	tt := NewLogFile()
	tt.Log = TestLogger{t}
	tt.FileConfig = []FileConfig{{
		FilePath:         filepath.Dir(agentLog.Name()) + string(filepath.Separator) + "test_*",
		FromBeginning:    true,
		PublishMultiLogs: true,
		Blacklist:        "^test_agent.log",
	}}
	tt.FileConfig[0].init()
	tt.started = true

	var serviceLog *os.File
	defer func() {
		if serviceLog != nil {
			os.Remove(serviceLog.Name())
		}
	}()
	go func() {
		_, err := agentLog.WriteString(logEntryString + "\n")
		require.NoError(t, err)

		time.Sleep(2 * time.Second)

		serviceLog, err = createTempFile("", "test_service.log")
		require.NoError(t, err)

		logEntryString = "This is from Service log"
		_, err = serviceLog.WriteString(logEntryString + "\n")
		require.NoError(t, err)
	}()

	var wg sync.WaitGroup
	c := 0
	for c < 4 {
		lsrcs := tt.FindLogSrc()
		for _, lsrc := range lsrcs {
			switch lsrc.Group() {
			case agentLog.Name():
				t.Errorf("Agent log should be blacklisted, but found : \n%v", lsrc.Group())
			default:
				wg.Add(1)
				lsrc.SetOutput(func(e logs.LogEvent) {
					if e != nil {
						if e.Message() != "This is from Service log" {
							t.Errorf("Wrong service log found : \n%v", e.Message())
						}
						wg.Done()
					}
				})
			}
			defer lsrc.Stop()
		}
		time.Sleep(1 * time.Second)
		c++
	}
	wg.Wait()
	tt.Stop()
}

func TestGenerateLogGroupName(t *testing.T) {
	multilineWaitPeriod = 10 * time.Millisecond
	fileName := "C:\\tmp\\soak Test\\tmp0.log"
	expectLogGroup := "C_/tmp/soak_Test/tmp0.log"
	logGroupName := generateLogGroupName(fileName)
	assert.Equal(t, expectLogGroup, logGroupName, fmt.Sprintf(
		"The log group name %s is not the same as %s.",
		logGroupName,
		expectLogGroup))

	fileName = "C:\\tes:t/fol,de%r\\tm p"
	expectLogGroup = "C_/tes_t/fol_de_r/tm_p"
	logGroupName = generateLogGroupName(fileName)
	assert.Equal(t, expectLogGroup, logGroupName, fmt.Sprintf(
		"The log group name %s is not the same as %s.",
		logGroupName,
		expectLogGroup))
}

func TestCleanupStateFolderTempFiles(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, os.WriteFile(source, []byte("line\n"), 0600))
	content := []byte("10\n" + source)
	stale := filepath.Join(dir, "app.log"+state.TempFileSuffix+"1")
	fresh := filepath.Join(dir, "app.log"+state.TempFileSuffix+"2")
	staleWinEvent := filepath.Join(dir, "Amazon_CloudWatch_WindowsEventLog_x"+state.TempFileSuffix+"3")
	for _, path := range []string{stale, fresh, staleWinEvent} {
		require.NoError(t, os.WriteFile(path, content, 0600))
	}
	old := time.Now().Add(-2 * state.StaleTempFileAge)
	require.NoError(t, os.Chtimes(stale, old, old))
	require.NoError(t, os.Chtimes(staleWinEvent, old, old))

	tt := NewLogFile()
	tt.Log = TestLogger{t}
	tt.FileStateFolder = dir
	tt.cleanupStateFolder()

	assert.NoFileExists(t, stale, "stale temp file should be removed even though its source still exists")
	assert.NoFileExists(t, staleWinEvent, "stale Windows Event Log temp file should be removed")
	assert.FileExists(t, fresh, "an in-flight temp file must not be touched")

	// The state file of a source literally named "app.log.tmp" is not a temp file and must be kept.
	otherSource := filepath.Join(filepath.Dir(source), "app.log.tmp")
	require.NoError(t, os.WriteFile(otherSource, []byte("line\n"), 0600))
	otherState := filepath.Join(dir, "app.log.tmp")
	require.NoError(t, os.WriteFile(otherState, []byte("10\n"+otherSource), 0600))
	require.NoError(t, os.Chtimes(otherState, old, old))
	tt.cleanupStateFolder()
	assert.FileExists(t, otherState)
}
