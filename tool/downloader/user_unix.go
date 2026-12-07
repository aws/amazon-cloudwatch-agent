// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package downloader

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/aws/amazon-cloudwatch-agent/internal/runasuser"
)

var geteuid = os.Geteuid

const userNotChangedWarning = "W! run_as_user change not applied: the agent keeps running as %q (this configuration sets %q). " +
	"To change the run user, apply the configuration as root, for example with sudo.\n"

func stageUser(multiConfig, fragment, content string) error {
	op := runasuser.Op{Action: multiConfig, Fragment: fragment}
	if multiConfig != "remove" && !strings.HasSuffix(fragment, ".yaml") {
		u, has, err := runasuser.UserFromJSON([]byte(content))
		if err != nil {
			if geteuid() == 0 {
				return runasuser.ClearStaged()
			}
			return nil
		}
		op.HasUser, op.User = has, u
	}

	if geteuid() != 0 {
		warnIfRunUserChanges(op)
		return nil
	}

	if err := runasuser.ClearStaged(); err != nil {
		return fmt.Errorf("unable to clear staged run-as-user change: %w", err)
	}
	if multiConfig == "default" {
		return runasuser.Stage(op)
	}
	cur, seeded, err := runasuser.Load()
	if err != nil {
		return fmt.Errorf("%w; %s", err, runasuser.ResetHint)
	}
	if seeded {
		if err := runasuser.Write(cur); err != nil {
			return fmt.Errorf("unable to record run user: %w", err)
		}
	}
	return runasuser.Stage(op)
}

func warnIfRunUserChanges(op runasuser.Op) {
	cur, err := runasuser.Read()
	if err != nil {
		return
	}
	next, err := cur.Apply(op)
	if err != nil {
		return
	}
	curUser, err1 := cur.User()
	nextUser, err2 := next.User()
	if err1 == nil && err2 == nil && curUser != nextUser {
		fmt.Printf(userNotChangedWarning, curUser, nextUser)
	}
}

func RunUserAction(action string) error {
	switch action {
	case "commit":
		return commitUser()
	case "remove-all":
		return clearUser()
	default:
		return fmt.Errorf("unknown run user action %q", action)
	}
}

func commitUser() error {
	if geteuid() != 0 {
		return nil
	}
	op, err := runasuser.ReadStaged()
	if errors.Is(err, runasuser.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	cur := runasuser.New()
	if op.Action != "default" {
		if cur, _, err = runasuser.Load(); err != nil {
			return err
		}
	}
	next, err := cur.Apply(*op)
	if err != nil {
		return err
	}
	if _, err := next.User(); err != nil {
		return err
	}
	if err := runasuser.Write(next); err != nil {
		return fmt.Errorf("unable to update run user: %w", err)
	}
	u, _ := next.User()
	fmt.Printf("I! run user recorded: %s\n", u)
	return runasuser.ClearStaged()
}

func clearUser() error {
	op := runasuser.Op{Action: "remove-all"}
	if geteuid() != 0 {
		warnIfRunUserChanges(op)
		return nil
	}
	cur, err := runasuser.Read()
	if err != nil {
		if cur, err = runasuser.Seed(); err != nil {
			cur = runasuser.New()
		}
	}
	next, _ := cur.Apply(op)
	if err := runasuser.Write(next); err != nil {
		return fmt.Errorf("unable to update run user: %w", err)
	}
	return runasuser.ClearStaged()
}
