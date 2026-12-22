// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package logfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-cloudwatch-agent/internal/state"
	"github.com/aws/amazon-cloudwatch-agent/logs"
	"github.com/aws/amazon-cloudwatch-agent/plugins/inputs/logfile/tail"
)

const resumeOlderContent = "old1\nold2\nold3\n"

type resumeFixture struct {
	logFile  *LogFile
	stateDir string
	older    string
	newest   string
}

type resumeOutput struct {
	lines  chan string
	exited chan struct{}
}

func newResumeFixture(t *testing.T, autoRemoval bool) *resumeFixture {
	t.Helper()
	origWait := multilineWaitPeriod
	multilineWaitPeriod = 10 * time.Millisecond
	t.Cleanup(func() { multilineWaitPeriod = origWait })
	dir := t.TempDir()
	f := &resumeFixture{
		stateDir: stateTempDir(t),
		older:    filepath.Join(dir, "app.log.1"),
		newest:   filepath.Join(dir, "app.log"),
	}
	require.NoError(t, os.WriteFile(f.older, []byte(resumeOlderContent), 0600))
	past := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(f.older, past, past))
	require.NoError(t, os.WriteFile(f.newest, []byte("new1\n"), 0600))

	f.logFile = NewLogFile()
	f.logFile.Log = TestLogger{t}
	f.logFile.FileStateFolder = f.stateDir
	f.logFile.FileConfig = []FileConfig{{
		FilePath:      filepath.Join(dir, "app.log*"),
		FromBeginning: true,
		AutoRemoval:   autoRemoval,
	}}
	require.NoError(t, f.logFile.FileConfig[0].init())
	f.logFile.started = true
	t.Cleanup(f.logFile.Stop)
	return f
}

func (f *resumeFixture) writeState(t *testing.T, name string, offset int) {
	t.Helper()
	f.writeRawState(t, name, fmt.Sprintf("%d\n%s", offset, name))
}

func (f *resumeFixture) writeRawState(t *testing.T, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(state.FilePath(f.stateDir, name), []byte(content), 0600))
}

// stateTempDir is removed on a best-effort basis, since state managers may still be saving.
func stateTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "state")
	require.NoError(t, err)
	t.Cleanup(func() {
		for i := 0; i < 50 && os.RemoveAll(dir) != nil; i++ {
			time.Sleep(20 * time.Millisecond)
		}
	})
	return dir
}

func startResumeSrcs(t *testing.T, srcs []logs.LogSrc) map[string]*resumeOutput {
	t.Helper()
	return startResumeSrcsWithAck(t, srcs, true)
}

func startResumeSrcsWithAck(t *testing.T, srcs []logs.LogSrc, ack bool) map[string]*resumeOutput {
	t.Helper()
	outputs := make(map[string]*resumeOutput, len(srcs))
	for _, src := range srcs {
		out := &resumeOutput{lines: make(chan string, 100), exited: make(chan struct{})}
		outputs[src.Description()] = out
		src.SetOutput(func(e logs.LogEvent) {
			if e == nil {
				close(out.exited)
				return
			}
			out.lines <- e.Message()
			if ack {
				e.Done()
			}
		})
		t.Cleanup(func() {
			src.Stop()
			select {
			case <-out.exited:
			case <-time.After(5 * time.Second):
				t.Errorf("tailer src for %s did not exit", src.Description())
			}
			<-src.(*tailerSrc).tailer.Dead()
		})
	}
	return outputs
}

func srcNames(srcs []logs.LogSrc) []string {
	names := make([]string, 0, len(srcs))
	for _, src := range srcs {
		names = append(names, src.Description())
	}
	return names
}

func requireLine(t *testing.T, out *resumeOutput, want string) {
	t.Helper()
	select {
	case got := <-out.lines:
		require.Equal(t, want, got)
	case <-time.After(5 * time.Second):
		require.Fail(t, "timed out waiting for line", want)
	}
}

func requireRemoved(t *testing.T, name string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := os.Stat(name)
		return errors.Is(err, fs.ErrNotExist)
	}, 5*time.Second, 20*time.Millisecond, "%s should be auto removed", name)
}

func TestLogsFileAutoRemovalResumesPartlyReadFile(t *testing.T) {
	f := newResumeFixture(t, true)
	f.writeState(t, f.older, len("old1\n"))

	srcs := f.logFile.FindLogSrc()
	require.ElementsMatch(t, []string{f.older, f.newest}, srcNames(srcs))
	outputs := startResumeSrcs(t, srcs)

	older := outputs[f.older]
	requireLine(t, older, "old2")
	requireLine(t, older, "old3")
	select {
	case <-older.exited:
	case <-time.After(5 * time.Second):
		require.Fail(t, "resumed file was not drained")
	}
	assert.Empty(t, older.lines)
	requireRemoved(t, f.older)

	newest := outputs[f.newest]
	requireLine(t, newest, "new1")
	select {
	case <-newest.exited:
		require.Fail(t, "newest file tailer stopped")
	default:
	}
	assert.FileExists(t, f.newest)
}

func TestLogsFileAutoRemovalResumeKeepsNewestTailer(t *testing.T) {
	f := newResumeFixture(t, true)

	srcs := f.logFile.FindLogSrc()
	require.Equal(t, []string{f.newest}, srcNames(srcs))
	newest := startResumeSrcs(t, srcs)[f.newest]
	requireLine(t, newest, "new1")

	f.writeState(t, f.older, len("old1\n"))
	srcs = f.logFile.FindLogSrc()
	require.Equal(t, []string{f.older}, srcNames(srcs))
	older := startResumeSrcs(t, srcs)[f.older]
	requireLine(t, older, "old2")
	requireLine(t, older, "old3")
	requireRemoved(t, f.older)

	file, err := os.OpenFile(f.newest, os.O_APPEND|os.O_WRONLY, 0600)
	require.NoError(t, err)
	_, err = file.WriteString("new2\n")
	require.NoError(t, err)
	require.NoError(t, file.Close())
	requireLine(t, newest, "new2")
	assert.FileExists(t, f.newest)
}

func TestLogsFileAutoRemovalSkipsOlderFileWithoutState(t *testing.T) {
	f := newResumeFixture(t, true)

	srcs := f.logFile.FindLogSrc()
	require.Equal(t, []string{f.newest}, srcNames(srcs))
	startResumeSrcs(t, srcs)
	assert.NoFileExists(t, state.FilePath(f.stateDir, f.older))
	assert.FileExists(t, f.older)
}

func TestLogsFileAutoRemovalSkipsFullyReadOlderFile(t *testing.T) {
	f := newResumeFixture(t, true)
	f.writeState(t, f.older, len(resumeOlderContent))

	srcs := f.logFile.FindLogSrc()
	require.Equal(t, []string{f.newest}, srcNames(srcs))
	startResumeSrcs(t, srcs)
	assert.FileExists(t, f.older)
	assert.FileExists(t, state.FilePath(f.stateDir, f.older))
}

func TestLogsFileNoAutoRemovalSkipsPartlyReadOlderFile(t *testing.T) {
	f := newResumeFixture(t, false)
	f.writeState(t, f.older, len("old1\n"))

	srcs := f.logFile.FindLogSrc()
	require.Equal(t, []string{f.newest}, srcNames(srcs))
	startResumeSrcs(t, srcs)
	assert.FileExists(t, f.older)
}

func TestGetTargetFilesSkipsTailedOlderFile(t *testing.T) {
	f := newResumeFixture(t, true)
	f.writeState(t, f.older, 5)
	fileconfig := &f.logFile.FileConfig[0]

	files, err := f.logFile.getTargetFiles(fileconfig)
	require.NoError(t, err)
	assert.Equal(t, []string{f.older, f.newest}, files)

	tailer, err := tail.TailFile(f.older, tail.Config{Follow: true, Poll: true})
	require.NoError(t, err)
	t.Cleanup(func() {
		tailer.Halt()
		<-tailer.Dead()
	})
	f.logFile.configs[fileconfig] = map[string]*tailerSrc{f.older: {tailer: tailer}}
	files, err = f.logFile.getTargetFiles(fileconfig)
	require.NoError(t, err)
	assert.Equal(t, []string{f.newest}, files)
}

func TestLogsFileAutoRemovalResumesFileWithGap(t *testing.T) {
	f := newResumeFixture(t, true)
	f.logFile.MaxPersistState = 10
	size := len(resumeOlderContent)
	f.writeRawState(t, f.older, fmt.Sprintf("%d\n%s\n0-5,10-%d", size, f.older, size))

	srcs := f.logFile.FindLogSrc()
	require.ElementsMatch(t, []string{f.older, f.newest}, srcNames(srcs))
	outputs := startResumeSrcs(t, srcs)

	requireLine(t, outputs[f.older], "old2")
	requireRemoved(t, f.older)
	requireLine(t, outputs[f.newest], "new1")
	assert.FileExists(t, f.newest)
}

func TestHasUnreadData(t *testing.T) {
	ranges := func(t *testing.T, content string) state.RangeList {
		t.Helper()
		dir := t.TempDir()
		cfg := state.ManagerConfig{StateFileDir: dir, Name: "app.log", MaxPersistedItems: 10}
		require.NoError(t, os.WriteFile(cfg.StateFilePath(), []byte(content), 0600))
		restored, err := state.ReadFileRanges(cfg)
		require.NoError(t, err)
		return restored
	}
	for _, tc := range []struct {
		name    string
		content string
		size    int64
		want    bool
	}{
		{"offset below size", "10\napp.log", 15, true},
		{"offset at size", "15\napp.log", 15, false},
		{"offset past size", "20\napp.log", 15, false},
		{"gap before size", "15\napp.log\n0-5,10-15", 15, true},
		{"contiguous ranges", "15\napp.log\n0-10,10-15", 15, false},
		{"gap past size", "30\napp.log\n0-15,20-30", 15, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, hasUnreadData(ranges(t, tc.content), tc.size))
		})
	}
}

func TestGetTargetFilesSelectsNewestAndOrdersResumed(t *testing.T) {
	dir := t.TempDir()
	stateDir := t.TempDir()
	base := time.Now().Add(-time.Hour)
	files := []struct {
		name  string
		age   time.Duration
		state bool
	}{
		{"app.log.3", 3 * time.Minute, true},
		{"app.log.1", 1 * time.Minute, true},
		{"app.log.4", 4 * time.Minute, false},
		{"app.log.2", 2 * time.Minute, true},
		{"app.log", 0, true},
	}
	lf := NewLogFile()
	lf.Log = TestLogger{t}
	lf.FileStateFolder = stateDir
	for _, f := range files {
		name := filepath.Join(dir, f.name)
		require.NoError(t, os.WriteFile(name, []byte(resumeOlderContent), 0600))
		mtime := base.Add(-f.age)
		require.NoError(t, os.Chtimes(name, mtime, mtime))
		if f.state {
			content := fmt.Sprintf("5\n%s", name)
			require.NoError(t, os.WriteFile(state.FilePath(stateDir, name), []byte(content), 0600))
		}
	}
	fileconfig := &FileConfig{FilePath: filepath.Join(dir, "app.log*"), FromBeginning: true, AutoRemoval: true}
	require.NoError(t, fileconfig.init())

	want := []string{
		filepath.Join(dir, "app.log.3"),
		filepath.Join(dir, "app.log"),
	}
	for i := 0; i < 50; i++ {
		lf.resumed = nil
		got, err := lf.getTargetFiles(fileconfig)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}

func TestGetTargetFilesBreaksMtimeTiesByName(t *testing.T) {
	dir := t.TempDir()
	stateDir := t.TempDir()
	mtime := time.Now().Add(-time.Hour)
	lf := NewLogFile()
	lf.Log = TestLogger{t}
	lf.FileStateFolder = stateDir
	for _, n := range []string{"app.log.a", "app.log.b", "app.log.c"} {
		name := filepath.Join(dir, n)
		require.NoError(t, os.WriteFile(name, []byte(resumeOlderContent), 0600))
		require.NoError(t, os.Chtimes(name, mtime, mtime))
		content := fmt.Sprintf("5\n%s", name)
		require.NoError(t, os.WriteFile(state.FilePath(stateDir, name), []byte(content), 0600))
	}
	fileconfig := &FileConfig{FilePath: filepath.Join(dir, "app.log*"), FromBeginning: true, AutoRemoval: true}
	require.NoError(t, fileconfig.init())

	want := []string{
		filepath.Join(dir, "app.log.a"),
		filepath.Join(dir, "app.log.c"),
	}
	for i := 0; i < 50; i++ {
		lf.resumed = nil
		got, err := lf.getTargetFiles(fileconfig)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}

func TestLogsFileAutoRemovalResumesOneFileAtATime(t *testing.T) {
	f := newResumeFixture(t, true)
	second := filepath.Join(filepath.Dir(f.older), "app.log.2")
	require.NoError(t, os.WriteFile(second, []byte(resumeOlderContent), 0600))
	older := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(second, older, older))
	f.writeState(t, f.older, 5)
	f.writeState(t, second, 5)

	srcs := f.logFile.FindLogSrc()
	require.ElementsMatch(t, []string{second, f.newest}, srcNames(srcs))
	outputs := startResumeSrcs(t, srcs)
	requireLine(t, outputs[second], "old2")
	requireLine(t, outputs[second], "old3")
	requireRemoved(t, second)

	var next []logs.LogSrc
	require.Eventually(t, func() bool {
		next = append(next, f.logFile.FindLogSrc()...)
		return len(next) > 0
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, []string{f.older}, srcNames(next))
	outputs = startResumeSrcs(t, next)
	requireLine(t, outputs[f.older], "old2")
	requireRemoved(t, f.older)
	assert.FileExists(t, f.newest)
}

func TestLogsFileAutoRemovalResumesFileOnce(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory the agent cannot remove files from")
	}
	f := newResumeFixture(t, true)
	f.writeState(t, f.older, 5)
	dir := filepath.Dir(f.older)
	require.NoError(t, os.Chmod(dir, 0500))
	t.Cleanup(func() { os.Chmod(dir, 0700) })

	srcs := f.logFile.FindLogSrc()
	require.ElementsMatch(t, []string{f.older, f.newest}, srcNames(srcs))
	outputs := startResumeSrcsWithAck(t, srcs, false)
	requireLine(t, outputs[f.older], "old2")
	requireLine(t, outputs[f.older], "old3")
	select {
	case <-outputs[f.older].exited:
	case <-time.After(5 * time.Second):
		t.Fatal("resumed tailer src did not exit")
	}
	require.FileExists(t, f.older)

	for i := 0; i < 5; i++ {
		assert.Empty(t, srcNames(f.logFile.FindLogSrc()))
	}
}

func TestLogsFileStopWithoutOutputReleasesFile(t *testing.T) {
	f := newResumeFixture(t, true)
	srcs := f.logFile.FindLogSrc()
	require.Equal(t, []string{f.newest}, srcNames(srcs))
	srcs[0].Stop()

	select {
	case <-srcs[0].(*tailerSrc).tailer.Dead():
	case <-time.After(5 * time.Second):
		t.Fatal("tailer kept running after its source stopped")
	}
	assert.Empty(t, f.logFile.FindLogSrc())
	assert.FileExists(t, f.newest)
}

func TestLogsFileStopWithoutOutputKeepsResuming(t *testing.T) {
	f := newResumeFixture(t, true)
	second := filepath.Join(filepath.Dir(f.older), "app.log.2")
	require.NoError(t, os.WriteFile(second, []byte(resumeOlderContent), 0600))
	older := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(second, older, older))
	f.writeState(t, f.older, 5)
	f.writeState(t, second, 5)

	srcs := f.logFile.FindLogSrc()
	require.ElementsMatch(t, []string{second, f.newest}, srcNames(srcs))
	for _, src := range srcs {
		if src.Description() == second {
			src.Stop()
		}
	}

	next := f.logFile.FindLogSrc()
	require.Equal(t, []string{f.older}, srcNames(next))
	outputs := startResumeSrcs(t, next)
	requireLine(t, outputs[f.older], "old2")
	requireRemoved(t, f.older)
	assert.FileExists(t, second)
}

func TestLogsFileStopManySourcesWithoutOutputDoesNotBlock(t *testing.T) {
	dir := t.TempDir()
	const n = 150
	for i := 0; i < n; i++ {
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("app%03d.log", i)), []byte("line\n"), 0600))
	}
	lf := NewLogFile()
	lf.Log = TestLogger{t}
	lf.FileConfig = []FileConfig{{
		FilePath:         filepath.Join(dir, "app*.log"),
		FromBeginning:    true,
		AutoRemoval:      true,
		PublishMultiLogs: true,
	}}
	require.NoError(t, lf.FileConfig[0].init())
	lf.started = true
	t.Cleanup(lf.Stop)

	done := make(chan []logs.LogSrc)
	go func() {
		srcs := lf.FindLogSrc()
		for _, src := range srcs {
			src.Stop()
		}
		lf.FindLogSrc()
		done <- srcs
	}()
	select {
	case srcs := <-done:
		require.Len(t, srcs, n)
	case <-time.After(10 * time.Second):
		t.Fatal("stopping sources that never started blocked discovery")
	}
}

func TestLogsFileAutoRemovalResumeSendsLastLineWithoutNewline(t *testing.T) {
	f := newResumeFixture(t, true)
	require.NoError(t, os.WriteFile(f.older, []byte("old1\nold2"), 0600))
	past := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(f.older, past, past))
	f.writeState(t, f.older, len("old1\n"))

	srcs := f.logFile.FindLogSrc()
	require.ElementsMatch(t, []string{f.older, f.newest}, srcNames(srcs))
	outputs := startResumeSrcs(t, srcs)
	requireLine(t, outputs[f.older], "old2")
	requireRemoved(t, f.older)
}
