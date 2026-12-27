// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package state

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"time"
)

const (
	// FileMode is the file permissions used for the state file.
	FileMode       = 0644
	maxFileNameLen = 255
	nameHashLen    = 16
)

// Queue handles queued state changes.
type Queue[T any] interface {
	ID() string
	// Enqueue the current state in memory.
	Enqueue(state T)
}

// Manager handles persistence of state.
type Manager[I, O any] interface {
	Queue[I]
	// Restore loads the previous state.
	Restore() (O, error)
	// Run starts the update/save loop.
	Run(ch Notification)
}

// Notification contains channels used to stop the Manager run loop.
type Notification struct {
	Delete chan struct{}
	Done   chan struct{}
}

// ManagerConfig provides all options available to configure a Manager.
type ManagerConfig struct {
	// Name is the metadata that will be persisted in the last line of the state file.
	Name string
	// StateFileDir is the directory where the state file will be written to.
	StateFileDir string
	// StateFilePrefix is an optional prefix added to the filename. Can be used to group state files.
	StateFilePrefix string
	// QueueSize determines the size of the internal buffer for pending state changes.
	QueueSize int
	// SaveInterval determines how often the state is persisted.
	SaveInterval time.Duration
	// MaxPersistedItems is the maximum number of items to persist in the saved state. If zero or negative, the
	// persistence is unbounded.
	MaxPersistedItems      int
	LegacyName             string
	KeepLegacyOnTruncation bool
}

// StateFilePath returns the full path to the state file.
func (c ManagerConfig) StateFilePath() string {
	return FilePath(c.StateFileDir, c.StateFilePrefix+c.Name)
}

func (c ManagerConfig) legacyStateFilePath() string {
	if c.StateFileDir == "" {
		return ""
	}
	return filepath.Join(c.StateFileDir, escapeFilePath(c.StateFilePrefix+c.Name))
}

func FilePath(dir, name string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, fileName(name))
}

func fileName(name string) string {
	sum := sha256.Sum256([]byte(name))
	suffix := "_" + hex.EncodeToString(sum[:nameHashLen])
	escaped := escapeFilePath(name)
	if limit := maxFileNameLen - len(suffix); len(escaped) > limit {
		escaped = strings.ToValidUTF8(escaped[:limit], "")
	}
	return escaped + suffix
}

func ClearSharedLegacyNames(cfgs []ManagerConfig) {
	count := make(map[string]int, len(cfgs))
	for _, cfg := range cfgs {
		count[cfg.legacyStateFilePath()]++
	}
	for i := range cfgs {
		if count[cfgs[i].legacyStateFilePath()] > 1 {
			cfgs[i].LegacyName = ""
		}
	}
}

func escapeFilePath(filePath string) string {
	escapedFilePath := filepath.ToSlash(filePath)
	escapedFilePath = strings.ReplaceAll(escapedFilePath, "/", "_")
	escapedFilePath = strings.ReplaceAll(escapedFilePath, " ", "_")
	escapedFilePath = strings.ReplaceAll(escapedFilePath, ":", "_")
	return escapedFilePath
}
