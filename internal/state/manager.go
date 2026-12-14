// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package state

import (
	"bytes"
	"errors"
	"log"
	"os"
	"sync/atomic"
	"time"
)

const (
	// defaultSaveInterval is the default duration between state file saves
	defaultSaveInterval = 100 * time.Millisecond
	// defaultQueueSize is the default capacity of the offset queue
	defaultQueueSize = 2000
	// dropLogInterval is the minimum duration between offset range drop logs.
	dropLogInterval = 30 * time.Second
)

type rangeManager struct {
	name                   string
	stateFilePath          string
	legacyFilePath         string
	legacyName             string
	quiet                  bool
	keepLegacyOnTruncation bool
	queue                  chan Range
	saveInterval           time.Duration
	maxPersistedItems      int
	replaceTrackerCh       chan RangeTracker

	// dropped counts offset ranges discarded because the queue was full. Accessed atomically.
	dropped     atomic.Uint64
	lastDropLog atomic.Int64
}

// FileRangeManager is a state manager that handles the Range.
type FileRangeManager Manager[Range, RangeList]

var _ FileRangeManager = (*rangeManager)(nil)

var errStateNameMismatch = errors.New("state file belongs to a different file")

func NewFileRangeManager(cfg ManagerConfig) FileRangeManager {
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = defaultQueueSize
	}
	if cfg.SaveInterval <= 0 {
		cfg.SaveInterval = defaultSaveInterval
	}
	return &rangeManager{
		name:                   cfg.Name,
		stateFilePath:          cfg.StateFilePath(),
		legacyFilePath:         cfg.legacyStateFilePath(),
		legacyName:             cfg.LegacyName,
		keepLegacyOnTruncation: cfg.KeepLegacyOnTruncation,
		queue:                  make(chan Range, cfg.QueueSize),
		saveInterval:           cfg.SaveInterval,
		maxPersistedItems:      cfg.MaxPersistedItems,
		replaceTrackerCh:       make(chan RangeTracker, 1),
	}
}

func (m *rangeManager) ID() string {
	return m.name
}

// Enqueue the Range. Will drop the oldest in the queue if full.
//
// Both operations are non-blocking by design: Run drains the queue concurrently, so a queue
// observed full at the send may already be empty at the receive. Dropping the oldest keeps the
// freshest offsets, costing duplicate records after a restart rather than lost ones. Each
// iteration either enqueues the item or frees a slot, so the loop always terminates.
func (m *rangeManager) Enqueue(item Range) {
	for {
		select {
		case m.queue <- item:
			return
		default:
		}
		select {
		case old := <-m.queue:
			m.reportDrop(old)
		default:
		}
	}
}

// reportDrop records a dropped Range and logs at most once per dropLogInterval.
func (m *rangeManager) reportDrop(item Range) {
	total := m.dropped.Add(1)
	now := time.Now()
	last := m.lastDropLog.Load()
	if now.UnixNano()-last < int64(dropLogInterval) {
		return
	}
	// Only the CAS winner logs.
	if !m.lastDropLog.CompareAndSwap(last, now.UnixNano()) {
		return
	}
	log.Printf("D! Offset range queue is full for %s. Dropped offset range: %s (%d dropped in total)", m.stateFilePath, item, total)
}

// Dropped returns the number of offset ranges discarded because the queue was full.
func (m *rangeManager) Dropped() uint64 {
	return m.dropped.Load()
}

// Restore the ranges if the state file exists.
func (m *rangeManager) Restore() (RangeList, error) {
	content, err := m.read()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			log.Printf("D! No state file exists for %s", m.name)
		} else {
			log.Printf("W! Failed to read state file for %s: %v", m.name, err)
		}
		return RangeList{}, err
	}
	tracker := newRangeTracker(m.name, m.maxPersistedItems)
	if err = tracker.UnmarshalText(content); err != nil {
		log.Printf("W! Invalid state file content: %v", err)
		return RangeList{}, err
	}
	restored := tracker.Ranges()
	m.replaceTrackerCh <- tracker
	log.Printf("I! Reading from offset range %s in %s", restored, m.name)
	return restored, nil
}

// ReadFileRanges returns the ranges persisted for cfg without creating, copying or removing state files.
func ReadFileRanges(cfg ManagerConfig) (RangeList, error) {
	m := &rangeManager{
		name:              cfg.Name,
		stateFilePath:     cfg.StateFilePath(),
		legacyFilePath:    cfg.legacyStateFilePath(),
		legacyName:        cfg.LegacyName,
		maxPersistedItems: cfg.MaxPersistedItems,
		quiet:             true,
	}
	content, _, err := m.peek()
	if err != nil {
		return RangeList{}, err
	}
	tracker := newRangeTracker(m.name, m.maxPersistedItems)
	if err = tracker.UnmarshalText(content); err != nil {
		return RangeList{}, err
	}
	return tracker.Ranges(), nil
}

func (m *rangeManager) read() ([]byte, error) {
	content, fromLegacy, err := m.peek()
	if err == nil && fromLegacy {
		m.copyLegacy(content)
	}
	return content, err
}

func (m *rangeManager) peek() ([]byte, bool, error) {
	if m.preferLegacy() {
		if content, err := m.readOwn(m.legacyFilePath); err == nil {
			return content, true, nil
		}
	}
	content, err := m.readOwn(m.stateFilePath)
	return content, false, err
}

func (m *rangeManager) readOwn(path string) ([]byte, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if path == m.legacyFilePath && m.holdsLegacyName(content) {
		offset, _, _ := bytes.Cut(content, []byte("\n"))
		return []byte(string(offset) + "\n" + m.name), nil
	}
	if name, ok := storedName(content); ok && name != m.name {
		if m.quiet {
			return nil, errStateNameMismatch
		}
		log.Printf("W! Ignoring state file %s for %s: it was written for %s", path, m.name, name)
		return nil, errStateNameMismatch
	}
	return content, nil
}

func (m *rangeManager) hasLegacy() bool {
	return m.legacyFilePath != "" && m.legacyFilePath != m.stateFilePath
}

func (m *rangeManager) preferLegacy() bool {
	if !m.hasLegacy() {
		return false
	}
	legacy, err := os.Stat(m.legacyFilePath)
	if err != nil {
		return false
	}
	current, err := os.Stat(m.stateFilePath)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	return !legacy.ModTime().Before(current.ModTime())
}

func (m *rangeManager) holdsLegacyName(content []byte) bool {
	if m.legacyName == "" {
		return false
	}
	_, rest, found := bytes.Cut(content, []byte("\n"))
	return found && string(rest) == m.legacyName
}

func (m *rangeManager) copyLegacy(content []byte) {
	if err := os.WriteFile(m.stateFilePath, content, FileMode); err != nil {
		log.Printf("W! Failed to copy state file %s to %s: %v", m.legacyFilePath, m.stateFilePath, err)
		return
	}
	log.Printf("I! Copied state file %s to %s", m.legacyFilePath, m.stateFilePath)
}

func (m *rangeManager) removeLegacy() {
	if !m.hasLegacy() {
		return
	}
	content, err := os.ReadFile(m.legacyFilePath)
	if err != nil {
		return
	}
	if name, ok := storedName(content); ok && name != m.name {
		return
	}
	if err = os.Remove(m.legacyFilePath); err != nil {
		log.Printf("W! Failed to remove state file %s: %v", m.legacyFilePath, err)
		return
	}
	log.Printf("I! Removed state file %s because %s was deleted or truncated", m.legacyFilePath, m.name)
}

func storedName(content []byte) (string, bool) {
	_, rest, found := bytes.Cut(content, []byte("\n"))
	if !found {
		return "", false
	}
	line, _, _ := bytes.Cut(rest, []byte("\n"))
	if len(line) == 0 {
		return "", false
	}
	return string(line), true
}

// save the ranges in the state file.
func (m *rangeManager) save(tracker RangeTracker) error {
	if m.stateFilePath == "" {
		return nil
	}
	data, err := tracker.MarshalText()
	if err != nil {
		return err
	}
	return os.WriteFile(m.stateFilePath, data, FileMode)
}

// Run starts the update/save loop.
func (m *rangeManager) Run(notification Notification) {
	t := time.NewTicker(m.saveInterval)
	defer t.Stop()

	var lastSeq uint64
	currentTracker := newRangeTracker(m.name, m.maxPersistedItems)
	shouldSave := false
	for {
		select {
		case replaceTracker := <-m.replaceTrackerCh:
			currentTracker = replaceTracker
		case item := <-m.queue:
			// truncation detected, clear tree
			if item.seq > lastSeq {
				lastSeq = item.seq
				currentTracker.Clear()
				if !m.keepLegacyOnTruncation {
					m.removeLegacy()
				}
			}
			changed := currentTracker.Insert(item)
			shouldSave = shouldSave || changed
		case <-t.C:
			if !shouldSave {
				continue
			}
			if err := m.save(currentTracker); err != nil {
				log.Printf("E! Error happened when saving state file (%s): %v", m.stateFilePath, err)
				continue
			}
			shouldSave = false
		case <-notification.Delete:
			log.Printf("W! Deleting state file (%s)", m.stateFilePath)
			if err := os.Remove(m.stateFilePath); err != nil {
				log.Printf("W! Error happened while deleting state file (%s) on cleanup: %v", m.stateFilePath, err)
			}
			m.removeLegacy()
			return
		case <-notification.Done:
			if err := m.save(currentTracker); err != nil {
				log.Printf("E! Error happened during final state file (%s) save, duplicate log maybe sent at next start: %v", m.stateFilePath, err)
			}
			return
		}
	}
}

type FileRangeQueue Queue[Range]

// RangeQueueBatcher is meant for merging continuous ranges before sending them to the FileRangeQueue.
type RangeQueueBatcher struct {
	queue FileRangeQueue
	r     Range
}

func NewRangeQueueBatcher(queue FileRangeQueue) *RangeQueueBatcher {
	return &RangeQueueBatcher{queue: queue}
}

// Merge stores the min start and max end between the current state and the provided range.
func (b *RangeQueueBatcher) Merge(r Range) {
	if !r.IsValid() {
		return
	}
	if !b.r.IsValid() {
		b.r = r
		return
	}
	b.r.start = min(b.r.start, r.start)
	b.r.end = max(b.r.end, r.end)
}

// Done enqueues the built range (if valid) on the queue.
func (b *RangeQueueBatcher) Done() {
	if b.queue != nil && b.r.IsValid() {
		b.queue.Enqueue(b.r)
	}
}
