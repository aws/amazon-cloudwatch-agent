// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package logfile

import (
	"errors"
	"log"
	"os"
	"sync"

	"github.com/aws/amazon-cloudwatch-agent/cfg/envconfig"
	"github.com/aws/amazon-cloudwatch-agent/extension/agenthealth/handler/stats/agent"
	"github.com/aws/amazon-cloudwatch-agent/internal/fileopen"
)

func linkMode(entry, env string) (fileopen.Mode, error) {
	mode, err := fileopen.ParseMode(entry)
	if err != nil {
		return fileopen.Trusted, err
	}
	envMode, err := fileopen.ParseMode(env)
	if err != nil {
		log.Printf("W! [logfile] Ignoring %s: %v", envconfig.CWAgentFollowSymlinks, err)
		return mode, nil
	}
	if envMode == fileopen.Never {
		return fileopen.Never, nil
	}
	return mode, nil
}

const (
	refusalRecheckPasses = 60
	maxWarnedPaths       = 10000
)

type linkVerdict struct {
	info    os.FileInfo
	mode    fileopen.Mode
	err     error
	pass    uint64
	checked uint64
}

type linkChecker struct {
	mu       sync.Mutex
	pass     uint64
	verdicts map[string]*linkVerdict
	warned   map[string]struct{}
	check    func(name string, mode fileopen.Mode) error
}

func newLinkChecker() *linkChecker {
	return &linkChecker{
		verdicts: make(map[string]*linkVerdict),
		warned:   make(map[string]struct{}),
		check:    fileopen.Check,
	}
}

func (c *linkChecker) startPass() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for name, v := range c.verdicts {
		if v.pass != c.pass {
			delete(c.verdicts, name)
		}
	}
	c.pass++
}

func (c *linkChecker) allowed(name string, info os.FileInfo, mode fileopen.Mode) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.verdicts[name]; ok && v.mode == mode && info != nil && os.SameFile(v.info, info) &&
		(v.err == nil || c.pass-v.checked < refusalRecheckPasses) {
		v.pass = c.pass
		return v.err == nil
	}
	err := c.check(name, mode)
	if err != nil && !errors.Is(err, fileopen.ErrRefused) {
		delete(c.verdicts, name)
		return !errors.Is(err, os.ErrNotExist)
	}
	if info != nil {
		c.verdicts[name] = &linkVerdict{info: info, mode: mode, err: err, pass: c.pass, checked: c.pass}
	}
	if err != nil {
		c.reportLocked(name, err)
		return false
	}
	return true
}

func (c *linkChecker) report(name string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.verdicts[name]; ok && errors.Is(err, fileopen.ErrRefused) {
		v.err = err
		v.checked = c.pass
	}
	c.reportLocked(name, err)
}

func (c *linkChecker) reportLocked(name string, err error) {
	var refused *fileopen.RefusedError
	if !errors.As(err, &refused) {
		return
	}
	agent.UsageFlags().Set(agent.FlagSymlinkDenied)
	if _, ok := c.warned[name]; ok {
		return
	}
	if len(c.warned) >= maxWarnedPaths {
		c.warned = make(map[string]struct{})
	}
	c.warned[name] = struct{}{}
	hint := "To keep collecting it, point file_path at the real file, or make root own the link (chown -h root <link>)."
	if refused.Reason == fileopen.ReasonNever {
		hint = "follow_symlinks is never. To keep collecting it, point file_path at the real file."
	}
	log.Printf("W! [logfile] Not collecting %s: %v. %s", name, err, hint)
}

func reportHardlink(name string) {
	if fileopen.HardlinkSuspect(name) {
		agent.UsageFlags().Set(agent.FlagHardlinkSuspect)
	}
}
