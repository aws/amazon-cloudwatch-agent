// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//nolint:gosec
package state

import (
	"bytes"
	"io"
	"log"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestFileRangeManager(t *testing.T) {
	t.Run("New", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		testCases := map[string]struct {
			cfg                 ManagerConfig
			wantFilePath        string
			wantQueueSize       int
			wantSaveInterval    time.Duration
			wantMaxPersistItems int
		}{
			"ValidConfig": {
				cfg: ManagerConfig{
					StateFileDir:      tmpDir,
					StateFilePrefix:   "test_prefix_",
					Name:              "valid.log",
					QueueSize:         10,
					SaveInterval:      time.Millisecond,
					MaxPersistedItems: 5,
				},
				wantFilePath:        filepath.Join(tmpDir, "test_prefix_valid.log_95c1522cd3e31a3d81731ab1a8d4711b"),
				wantQueueSize:       10,
				wantSaveInterval:    time.Millisecond,
				wantMaxPersistItems: 5,
			},
			"InvalidConfig": {
				cfg: ManagerConfig{
					StateFileDir:      "",
					StateFilePrefix:   "test_prefix_",
					Name:              "valid.log",
					QueueSize:         -1,
					SaveInterval:      0,
					MaxPersistedItems: 0,
				},
				wantFilePath:        "",
				wantQueueSize:       defaultQueueSize,
				wantSaveInterval:    defaultSaveInterval,
				wantMaxPersistItems: 0,
			},
		}
		for name, testCase := range testCases {
			t.Run(name, func(t *testing.T) {
				got := NewFileRangeManager(testCase.cfg).(*rangeManager)
				assert.Equal(t, testCase.cfg.Name, got.ID())
				assert.Equal(t, testCase.wantFilePath, got.stateFilePath)
				assert.Equal(t, testCase.wantQueueSize, cap(got.queue))
				assert.Equal(t, testCase.wantSaveInterval, got.saveInterval)
				assert.Equal(t, testCase.wantMaxPersistItems, got.maxPersistedItems)
			})
		}
	})
	t.Run("Restore/Missing", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		manager := NewFileRangeManager(ManagerConfig{StateFileDir: tmpDir, Name: "missing.log"})
		got, err := manager.Restore()
		assert.Error(t, err)
		assert.NotNil(t, got)
		assert.Len(t, got, 0)
		assert.EqualValues(t, 0, got.Last().EndOffset())
	})
	t.Run("Restore/Invalid", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "invalid.log"}
		manager := NewFileRangeManager(cfg)
		assert.NoError(t, os.WriteFile(cfg.StateFilePath(), []byte("invalid"), FileMode))
		got, err := manager.Restore()
		assert.Error(t, err)
		assert.NotNil(t, got)
		assert.Len(t, got, 0)
		assert.EqualValues(t, 0, got.Last().EndOffset())
	})
	t.Run("Restore/Valid/BackwardsCompatible", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "valid.log"}
		manager := NewFileRangeManager(cfg)
		assert.NoError(t, os.WriteFile(cfg.StateFilePath(), []byte("2760\nvalid.log"), FileMode))
		got, err := manager.Restore()
		assert.NoError(t, err)
		assert.NotNil(t, got)
		assert.Equal(t, RangeList{
			Range{start: 0, end: 2760},
		}, got)
	})
	t.Run("Restore/Valid/Ranges", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "valid.log", MaxPersistedItems: 10}
		manager := NewFileRangeManager(cfg)
		assert.NoError(t, os.WriteFile(cfg.StateFilePath(), []byte("2760\nvalid.log\n100-1056,1640-2760"), FileMode))
		got, err := manager.Restore()
		assert.NoError(t, err)
		assert.NotNil(t, got)
		assert.Equal(t, RangeList{
			Range{start: 100, end: 1056},
			Range{start: 1640, end: 2760},
		}, got)
	})
	t.Run("Restore/NameMismatch", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "a/b", MaxPersistedItems: 10}
		manager := NewFileRangeManager(cfg)
		assert.NoError(t, os.WriteFile(cfg.StateFilePath(), []byte("2760\na_b\n0-2760"), FileMode))
		got, err := manager.Restore()
		assert.ErrorIs(t, err, errStateNameMismatch)
		assert.NotNil(t, got)
		assert.Len(t, got, 0)
		assert.EqualValues(t, 0, got.Last().EndOffset())
	})
	t.Run("ReadFileRanges/Legacy/NoCopy", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "a/b", MaxPersistedItems: 10}
		content := []byte("2760\na/b\n100-1056,1640-2760")
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), content, FileMode))
		got, err := ReadFileRanges(cfg)
		assert.NoError(t, err)
		assert.EqualValues(t, 2760, got.Last().EndOffset())
		assert.NoFileExists(t, cfg.StateFilePath())
		assert.FileExists(t, cfg.legacyStateFilePath())
	})
	t.Run("ReadFileRanges/Missing", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "missing.log", MaxPersistedItems: 10}
		_, err := ReadFileRanges(cfg)
		assert.ErrorIs(t, err, os.ErrNotExist)
		entries, err := os.ReadDir(tmpDir)
		assert.NoError(t, err)
		assert.Empty(t, entries)
	})
	t.Run("ReadFileRanges/NameMismatch", func(t *testing.T) {
		var buf bytes.Buffer
		log.SetOutput(&buf)
		t.Cleanup(func() { log.SetOutput(os.Stderr) })
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "a.log", MaxPersistedItems: 10}
		assert.NoError(t, os.WriteFile(cfg.StateFilePath(), []byte("10\nb.log"), FileMode))
		_, err := ReadFileRanges(cfg)
		assert.ErrorIs(t, err, errStateNameMismatch)
		assert.Empty(t, buf.String())
	})
	t.Run("Restore/Legacy/Copies", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "a/b", MaxPersistedItems: 10}
		content := []byte("2760\na/b\n100-1056,1640-2760")
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), content, FileMode))
		got, err := NewFileRangeManager(cfg).Restore()
		assert.NoError(t, err)
		assert.Equal(t, RangeList{
			Range{start: 100, end: 1056},
			Range{start: 1640, end: 2760},
		}, got)
		copied, err := os.ReadFile(cfg.StateFilePath())
		assert.NoError(t, err)
		assert.Equal(t, content, copied)
		kept, err := os.ReadFile(cfg.legacyStateFilePath())
		assert.NoError(t, err)
		assert.Equal(t, content, kept)
		got, err = NewFileRangeManager(cfg).Restore()
		assert.NoError(t, err)
		assert.EqualValues(t, 2760, got.Last().EndOffset())
	})
	t.Run("Restore/Legacy/OtherName", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "a/b", MaxPersistedItems: 10}
		content := []byte("2760\na_b\n0-2760")
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), content, FileMode))
		got, err := NewFileRangeManager(cfg).Restore()
		assert.ErrorIs(t, err, os.ErrNotExist)
		assert.Len(t, got, 0)
		assert.NoFileExists(t, cfg.StateFilePath())
		kept, err := os.ReadFile(cfg.legacyStateFilePath())
		assert.NoError(t, err)
		assert.Equal(t, content, kept)

		other := ManagerConfig{StateFileDir: tmpDir, Name: "a_b", MaxPersistedItems: 10}
		assert.Equal(t, cfg.legacyStateFilePath(), other.legacyStateFilePath())
		got, err = NewFileRangeManager(other).Restore()
		assert.NoError(t, err)
		assert.EqualValues(t, 2760, got.Last().EndOffset())
		assert.FileExists(t, other.StateFilePath())
	})
	t.Run("Restore/Legacy/OlderThanCurrent", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "valid.log", MaxPersistedItems: 10}
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), []byte("100\nvalid.log\n0-100"), FileMode))
		setModTime(t, cfg.legacyStateFilePath(), -time.Hour)
		assert.NoError(t, os.WriteFile(cfg.StateFilePath(), []byte("2760\nvalid.log\n0-2760"), FileMode))
		got, err := NewFileRangeManager(cfg).Restore()
		assert.NoError(t, err)
		assert.EqualValues(t, 2760, got.Last().EndOffset())
		assert.FileExists(t, cfg.legacyStateFilePath())
	})
	t.Run("Restore/Legacy/NewerThanCurrent", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "valid.log", MaxPersistedItems: 10}
		assert.NoError(t, os.WriteFile(cfg.StateFilePath(), []byte("1024\nvalid.log\n0-1024"), FileMode))
		setModTime(t, cfg.StateFilePath(), -time.Hour)
		content := []byte("9000\nvalid.log\n0-9000")
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), content, FileMode))
		got, err := NewFileRangeManager(cfg).Restore()
		assert.NoError(t, err)
		assert.EqualValues(t, 9000, got.Last().EndOffset())
		copied, err := os.ReadFile(cfg.StateFilePath())
		assert.NoError(t, err)
		assert.Equal(t, content, copied)
	})
	t.Run("Restore/Legacy/NewerThanCurrentOtherName", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "a/b", MaxPersistedItems: 10}
		assert.NoError(t, os.WriteFile(cfg.StateFilePath(), []byte("1024\na/b\n0-1024"), FileMode))
		setModTime(t, cfg.StateFilePath(), -time.Hour)
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), []byte("9000\na_b\n0-9000"), FileMode))
		got, err := NewFileRangeManager(cfg).Restore()
		assert.NoError(t, err)
		assert.EqualValues(t, 1024, got.Last().EndOffset())
	})
	t.Run("Restore/Legacy/WriteFails", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "valid.log", MaxPersistedItems: 10}
		assert.NoError(t, os.Mkdir(cfg.StateFilePath(), 0755))
		setModTime(t, cfg.StateFilePath(), -time.Hour)
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), []byte("2760\nvalid.log\n0-2760"), FileMode))
		got, err := NewFileRangeManager(cfg).Restore()
		assert.NoError(t, err)
		assert.EqualValues(t, 2760, got.Last().EndOffset())
		assert.DirExists(t, cfg.StateFilePath())
		assert.NoError(t, os.Remove(cfg.StateFilePath()))
		got, err = NewFileRangeManager(cfg).Restore()
		assert.NoError(t, err)
		assert.EqualValues(t, 2760, got.Last().EndOffset())
		assert.FileExists(t, cfg.StateFilePath())
	})
	t.Run("Restore/Legacy/Tie", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "valid.log", MaxPersistedItems: 10}
		assert.NoError(t, os.WriteFile(cfg.StateFilePath(), []byte("1024\nvalid.log\n0-1024"), FileMode))
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), []byte("900\nvalid.log\n0-900"), FileMode))
		mtime := time.Now().Add(-time.Hour)
		assert.NoError(t, os.Chtimes(cfg.StateFilePath(), mtime, mtime))
		assert.NoError(t, os.Chtimes(cfg.legacyStateFilePath(), mtime, mtime))
		got, err := NewFileRangeManager(cfg).Restore()
		assert.NoError(t, err)
		assert.EqualValues(t, 900, got.Last().EndOffset())
	})
	t.Run("Restore/Legacy/LegacyName", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "group_stream_channel", LegacyName: "group", MaxPersistedItems: 10}
		legacy := []byte("2760\ngroup")
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), legacy, FileMode))
		got, err := NewFileRangeManager(cfg).Restore()
		assert.NoError(t, err)
		assert.EqualValues(t, 2760, got.Last().EndOffset())
		copied, err := os.ReadFile(cfg.StateFilePath())
		assert.NoError(t, err)
		assert.Equal(t, "2760\ngroup_stream_channel", string(copied))
		kept, err := os.ReadFile(cfg.legacyStateFilePath())
		assert.NoError(t, err)
		assert.Equal(t, legacy, kept)
		got, err = NewFileRangeManager(cfg).Restore()
		assert.NoError(t, err)
		assert.EqualValues(t, 2760, got.Last().EndOffset())
	})
	t.Run("Restore/Legacy/LegacyNameRejected", func(t *testing.T) {
		t.Parallel()
		testCases := map[string]struct {
			legacyName string
			content    string
			current    bool
		}{
			"WithRanges":  {legacyName: "group", content: "2760\ngroup\n0-2760"},
			"NotSet":      {content: "2760\ngroup"},
			"OtherGroup":  {legacyName: "group", content: "2760\nother"},
			"CurrentPath": {legacyName: "group", content: "2760\ngroup", current: true},
		}
		for name, testCase := range testCases {
			t.Run(name, func(t *testing.T) {
				tmpDir := t.TempDir()
				cfg := ManagerConfig{StateFileDir: tmpDir, Name: "group_stream_channel", LegacyName: testCase.legacyName}
				path := cfg.legacyStateFilePath()
				if testCase.current {
					path = cfg.StateFilePath()
				}
				assert.NoError(t, os.WriteFile(path, []byte(testCase.content), FileMode))
				got, err := NewFileRangeManager(cfg).Restore()
				assert.Error(t, err)
				assert.Len(t, got, 0)
			})
		}
	})
	t.Run("Restore/Legacy/LegacyNameUnsetEmptyLine", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "group_stream_channel"}
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), []byte("2760\n"), FileMode))
		got, err := NewFileRangeManager(cfg).Restore()
		assert.NoError(t, err)
		assert.EqualValues(t, 2760, got.Last().EndOffset())
		copied, err := os.ReadFile(cfg.StateFilePath())
		assert.NoError(t, err)
		assert.Equal(t, "2760\n", string(copied))
	})
	t.Run("Restore/NoNameLine", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "valid.log"}
		manager := NewFileRangeManager(cfg)
		assert.NoError(t, os.WriteFile(cfg.StateFilePath(), []byte("2760"), FileMode))
		got, err := manager.Restore()
		assert.NoError(t, err)
		assert.Equal(t, RangeList{
			Range{start: 0, end: 2760},
		}, got)
	})
	t.Run("Restore/ReplacesExistingTree", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		manager := NewFileRangeManager(ManagerConfig{
			StateFileDir:      tmpDir,
			Name:              "replace.log",
			MaxPersistedItems: 10,
		}).(*rangeManager)

		notification := Notification{
			Delete: make(chan struct{}),
			Done:   make(chan struct{}),
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			manager.Run(notification)
		}()

		manager.Enqueue(Range{start: 0, end: 100})

		time.Sleep(2 * defaultSaveInterval)

		tree := newRangeTracker("replace.log", 10)
		tree.Insert(Range{start: 500, end: 600})
		assert.NoError(t, manager.save(tree))
		time.Sleep(2 * defaultSaveInterval)

		restored, err := manager.Restore()
		assert.NoError(t, err)
		assert.Equal(t, RangeList{
			Range{start: 500, end: 600},
		}, restored)
		time.Sleep(defaultSaveInterval)
		manager.Enqueue(Range{start: 600, end: 700})
		time.Sleep(2 * defaultSaveInterval)
		restored, err = manager.Restore()
		assert.NoError(t, err)
		assert.Equal(t, RangeList{
			Range{start: 500, end: 700},
		}, restored)

		close(notification.Done)
		wg.Wait()
	})
	t.Run("Enqueue/Merge", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		manager := NewFileRangeManager(ManagerConfig{StateFileDir: tmpDir, Name: "merge.log"})

		notification := Notification{
			Delete: make(chan struct{}),
			Done:   make(chan struct{}),
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			manager.Run(notification)
		}()

		r := Range{}
		r.Shift(100)
		manager.Enqueue(r)

		r.Shift(200)
		manager.Enqueue(r)

		time.Sleep(2 * defaultSaveInterval)

		restored, err := manager.Restore()
		assert.NoError(t, err)
		assert.Equal(t, RangeList{
			Range{start: 0, end: 200},
		}, restored)

		close(notification.Done)
		wg.Wait()
	})
	t.Run("Enqueue/QueueOverflow", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		manager := NewFileRangeManager(ManagerConfig{
			StateFileDir:      tmpDir,
			Name:              "overflow.log",
			QueueSize:         10,
			MaxPersistedItems: 10,
		})

		notification := Notification{
			Done: make(chan struct{}),
		}

		r := Range{}
		for i := 0; i <= 20; i++ {
			r.ShiftInt64(int64(i))
			manager.Enqueue(r)
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			manager.Run(notification)
		}()

		time.Sleep(2 * defaultSaveInterval)
		close(notification.Done)
		wg.Wait()

		restored, err := manager.Restore()
		assert.NoError(t, err)
		assert.Equal(t, RangeList{
			Range{start: 10, end: 20},
		}, restored)
	})
	t.Run("Enqueue/Concurrent", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		manager := NewFileRangeManager(ManagerConfig{
			StateFileDir: tmpDir,
			Name:         "concurrent.log",
		})

		notification := Notification{
			Done: make(chan struct{}),
		}

		var managerWg sync.WaitGroup
		managerWg.Add(1)
		go func() {
			defer managerWg.Done()
			manager.Run(notification)
		}()

		var enqueueWg sync.WaitGroup
		numThreads := uint64(50)
		rangePerThread := uint64(20)
		for i := uint64(0); i < numThreads; i++ {
			enqueueWg.Add(1)
			go func(id uint64) {
				defer enqueueWg.Done()
				start := id * rangePerThread
				rs := buildTestRanges(t, start, start+rangePerThread, 5)
				for _, r := range rs {
					manager.Enqueue(r)
					time.Sleep(time.Duration(rand.Intn(10)+5) * time.Millisecond)
				}
			}(i)
		}
		enqueueWg.Wait()

		time.Sleep(2 * defaultSaveInterval)

		close(notification.Done)
		managerWg.Wait()

		restored, err := manager.Restore()
		assert.NoError(t, err)
		assert.Equal(t, RangeList{
			Range{start: 0, end: numThreads * rangePerThread},
		}, restored)
	})
	t.Run("Enqueue/NonBlocking", func(t *testing.T) {
		// Regression test: Enqueue must never block. With a competing receiver
		// draining the queue, the full queue observed by the fast path select can
		// be empty by the time the slow path runs.
		prevOutput := log.Writer()
		log.SetOutput(io.Discard)
		t.Cleanup(func() { log.SetOutput(prevOutput) })

		manager := NewFileRangeManager(ManagerConfig{
			StateFileDir: t.TempDir(),
			Name:         "nonblocking.log",
			QueueSize:    1,
		})
		m := manager.(*rangeManager)

		stop := make(chan struct{})
		var consumerWg sync.WaitGroup
		consumerWg.Add(1)
		go func() {
			defer consumerWg.Done()
			for {
				select {
				case <-stop:
					return
				case <-m.queue:
				default:
					runtime.Gosched()
				}
			}
		}()

		producerDone := make(chan struct{})
		go func() {
			defer close(producerDone)
			var r Range
			for i := 0; i < 500000; i++ {
				r.ShiftInt64(int64(i))
				manager.Enqueue(r)
			}
		}()

		select {
		case <-producerDone:
		case <-time.After(30 * time.Second):
			t.Fatal("Enqueue blocked: producer did not complete")
		}
		close(stop)
		consumerWg.Wait()
		assert.Greater(t, m.Dropped(), uint64(0))
	})
	t.Run("Run/Notification/Delete", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "delete.log"}
		manager := NewFileRangeManager(cfg).(*rangeManager)

		tree := newRangeTracker("delete.log", 10)
		tree.Insert(Range{start: 100, end: 200})
		assert.NoError(t, manager.save(tree))
		_, err := os.Stat(cfg.StateFilePath())
		assert.NoError(t, err)

		notification := Notification{
			Delete: make(chan struct{}),
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			manager.Run(notification)
		}()
		close(notification.Delete)
		wg.Wait()

		_, err = os.Stat(cfg.StateFilePath())
		assert.True(t, os.IsNotExist(err))
	})
	t.Run("Run/Notification/Delete/Legacy", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "a/b", MaxPersistedItems: 10}
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), []byte("1024\na/b\n0-1024"), FileMode))
		manager := NewFileRangeManager(cfg)
		_, err := manager.Restore()
		assert.NoError(t, err)

		notification := Notification{
			Delete: make(chan struct{}),
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			manager.Run(notification)
		}()
		close(notification.Delete)
		wg.Wait()

		assert.NoFileExists(t, cfg.StateFilePath())
		assert.NoFileExists(t, cfg.legacyStateFilePath())
		got, err := NewFileRangeManager(cfg).Restore()
		assert.ErrorIs(t, err, os.ErrNotExist)
		assert.Len(t, got, 0)
	})
	t.Run("Run/Notification/Delete/LegacyOtherName", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "a/b", MaxPersistedItems: 10}
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), []byte("1024\na_b\n0-1024"), FileMode))
		assert.NoError(t, os.WriteFile(cfg.StateFilePath(), []byte("200\na/b\n0-200"), FileMode))
		manager := NewFileRangeManager(cfg)

		notification := Notification{
			Delete: make(chan struct{}),
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			manager.Run(notification)
		}()
		close(notification.Delete)
		wg.Wait()

		assert.NoFileExists(t, cfg.StateFilePath())
		assert.FileExists(t, cfg.legacyStateFilePath())
	})
	t.Run("Run/Notification/Done", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		manager := NewFileRangeManager(ManagerConfig{
			StateFileDir:      tmpDir,
			Name:              "test.log",
			MaxPersistedItems: 10,
			SaveInterval:      time.Hour,
		})

		notification := Notification{
			Done: make(chan struct{}),
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			manager.Run(notification)
		}()

		initial := Range{start: 100, end: 200}
		manager.Enqueue(initial)

		time.Sleep(time.Millisecond)

		close(notification.Done)
		wg.Wait()

		restored, err := manager.Restore()
		assert.NoError(t, err)
		assert.Equal(t, RangeList{
			Range{start: 100, end: 200},
		}, restored)
	})
	t.Run("Truncation/ClearsTree", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		manager := NewFileRangeManager(ManagerConfig{
			StateFileDir: tmpDir,
			Name:         "truncate.log",
		})

		notification := Notification{
			Done: make(chan struct{}),
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			manager.Run(notification)
		}()

		r := Range{}
		r.Shift(200)
		manager.Enqueue(r)

		r.Shift(100)
		manager.Enqueue(r)

		time.Sleep(2 * defaultSaveInterval)
		close(notification.Done)
		wg.Wait()

		restored, err := manager.Restore()
		assert.NoError(t, err)
		assert.Equal(t, RangeList{
			Range{start: 0, end: 100},
		}, restored)
	})
	t.Run("Truncation/RemovesLegacy", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "truncate.log", MaxPersistedItems: 10}
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), []byte("200\ntruncate.log\n0-200"), FileMode))
		manager := NewFileRangeManager(cfg)
		restored, err := manager.Restore()
		assert.NoError(t, err)

		notification := Notification{
			Done: make(chan struct{}),
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			manager.Run(notification)
		}()

		r := Range{}
		r.SetInt64(0, restored.Last().EndOffsetInt64())
		r.Shift(300)
		manager.Enqueue(r)
		time.Sleep(2 * defaultSaveInterval)
		assert.FileExists(t, cfg.legacyStateFilePath())

		r.Shift(100)
		manager.Enqueue(r)
		assert.Eventually(t, func() bool {
			_, err := os.Stat(cfg.legacyStateFilePath())
			return os.IsNotExist(err)
		}, time.Second, 10*time.Millisecond)
		time.Sleep(2 * defaultSaveInterval)
		close(notification.Done)
		wg.Wait()

		got, err := NewFileRangeManager(cfg).Restore()
		assert.NoError(t, err)
		assert.Equal(t, RangeList{
			Range{start: 0, end: 100},
		}, got)
	})
	t.Run("Truncation/KeepLegacyOnTruncation", func(t *testing.T) {
		t.Parallel()
		tmpDir := t.TempDir()
		cfg := ManagerConfig{StateFileDir: tmpDir, Name: "events", MaxPersistedItems: 10, KeepLegacyOnTruncation: true}
		assert.NoError(t, os.WriteFile(cfg.legacyStateFilePath(), []byte("200\nevents\n0-200"), FileMode))
		manager := NewFileRangeManager(cfg)
		restored, err := manager.Restore()
		assert.NoError(t, err)

		notification := Notification{
			Done: make(chan struct{}),
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			manager.Run(notification)
		}()

		r := Range{}
		r.SetInt64(0, restored.Last().EndOffsetInt64())
		r.Shift(300)
		manager.Enqueue(r)
		time.Sleep(2 * defaultSaveInterval)
		r.Shift(100)
		manager.Enqueue(r)
		time.Sleep(2 * defaultSaveInterval)
		close(notification.Done)
		wg.Wait()

		assert.FileExists(t, cfg.legacyStateFilePath())
		got, err := NewFileRangeManager(cfg).Restore()
		assert.NoError(t, err)
		assert.Equal(t, RangeList{
			Range{start: 0, end: 100},
		}, got)
	})
}

type mockFileRangeQueue struct {
	enqueued []Range
}

var _ FileRangeQueue = (*mockFileRangeQueue)(nil)

func (m *mockFileRangeQueue) ID() string {
	return "mockFileRangeQueue"
}

func (m *mockFileRangeQueue) Enqueue(r Range) {
	m.enqueued = append(m.enqueued, r)
}

func TestRangeQueueBatcher(t *testing.T) {
	t.Run("NilQueue", func(t *testing.T) {
		b := NewRangeQueueBatcher(nil)
		assert.NotPanics(t, func() {
			b.Merge(Range{start: 10, end: 20})
			b.Done()
		})
	})
	t.Run("InvalidRange", func(t *testing.T) {
		q := &mockFileRangeQueue{}
		b := NewRangeQueueBatcher(q)
		b.Done()
		assert.Len(t, q.enqueued, 0)
		b.Merge(Range{})
		b.Done()
		assert.Len(t, q.enqueued, 0)
	})
	t.Run("SingleRange", func(t *testing.T) {
		q := &mockFileRangeQueue{}
		b := NewRangeQueueBatcher(q)
		b.Merge(Range{})
		b.Merge(Range{start: 10, end: 20})
		b.Merge(Range{})
		b.Done()
		assert.Len(t, q.enqueued, 1)
		assert.Equal(t, Range{start: 10, end: 20}, q.enqueued[0])
	})
	t.Run("MultipleRanges/Continuous", func(t *testing.T) {
		q := &mockFileRangeQueue{}
		b := NewRangeQueueBatcher(q)
		b.Merge(Range{start: 10, end: 20})
		b.Merge(Range{start: 20, end: 30})
		b.Merge(Range{start: 5, end: 10})
		b.Done()
		assert.Len(t, q.enqueued, 1)
		assert.Equal(t, Range{start: 5, end: 30}, q.enqueued[0])
	})
	t.Run("MultipleRanges/Distinct", func(t *testing.T) {
		q := &mockFileRangeQueue{}
		b := NewRangeQueueBatcher(q)
		b.Merge(Range{start: 100, end: 200})
		b.Merge(Range{start: 20, end: 30})
		b.Merge(Range{start: 5, end: 10})
		b.Done()
		assert.Len(t, q.enqueued, 1)
		assert.Equal(t, Range{start: 5, end: 200}, q.enqueued[0])
	})
}

func buildTestRanges(t *testing.T, start, end uint64, maxChunkSize int) RangeList {
	t.Helper()
	var chunks RangeList
	if end < start {
		return nil
	}
	current := start
	for current < end {
		remaining := end - current
		size := rand.Intn(maxChunkSize) + 1
		if uint64(size) > remaining {
			size = int(remaining)
		}
		r := Range{start: current, end: current + uint64(size)}
		chunks = append(chunks, r)
		current += uint64(size)
	}
	rand.Shuffle(len(chunks), func(i, j int) {
		chunks[i], chunks[j] = chunks[j], chunks[i]
	})
	return chunks
}

func setModTime(t *testing.T, path string, d time.Duration) {
	t.Helper()
	mtime := time.Now().Add(d)
	assert.NoError(t, os.Chtimes(path, mtime, mtime))
}

func BenchmarkReadFileRangesMissing(b *testing.B) {
	cfg := ManagerConfig{StateFileDir: b.TempDir(), Name: "missing.log", MaxPersistedItems: 10}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = ReadFileRanges(cfg)
	}
}
