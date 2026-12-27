// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package fileopen

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

type Mode int

const (
	Trusted Mode = iota
	Never
)

const (
	trustedName = "trusted"
	neverName   = "never"
)

func (m Mode) String() string {
	if m == Never {
		return neverName
	}
	return trustedName
}

func ParseMode(value string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", trustedName:
		return Trusted, nil
	case neverName:
		return Never, nil
	}
	return Trusted, fmt.Errorf("invalid value %q, expected %q or %q", value, trustedName, neverName)
}

var ErrRefused = errors.New("link refused")

type Reason string

const (
	ReasonNever           Reason = "links are not followed"
	ReasonOtherFilesystem Reason = "link is on a different filesystem from its target"
	ReasonOwnerCannotRead Reason = "link owner cannot read the target"
	ReasonOwnerMismatch   Reason = "link owner does not own the target"
	ReasonCheckFailed     Reason = "access check for the link owner failed"
	ReasonChanged         Reason = "path changed while it was being checked"
)

type RefusedError struct {
	Path   string
	Reason Reason
	Owner  int
	Err    error
}

func (e *RefusedError) Error() string {
	msg := fmt.Sprintf("refused to open %s: %s", e.Path, e.Reason)
	if e.Owner >= 0 {
		msg += fmt.Sprintf(" (link owner uid %d)", e.Owner)
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *RefusedError) Is(target error) bool {
	return target == ErrRefused
}

func (e *RefusedError) Unwrap() error {
	return e.Err
}

func refused(path string, reason Reason, owner int, err error) error {
	return &RefusedError{Path: path, Reason: reason, Owner: owner, Err: err}
}

func Open(name string, mode Mode) (*os.File, error) {
	return open(name, mode)
}

func Check(name string, mode Mode) error {
	return check(name, mode)
}

func HardlinkSuspect(name string) bool {
	return hardlinkSuspect(name)
}

func Remove(name string, mode Mode) error {
	return remove(name, mode)
}
