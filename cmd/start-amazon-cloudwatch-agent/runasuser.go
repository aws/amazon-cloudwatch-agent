// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package main

import (
	"fmt"
	"log"
	"os"
	"strconv"

	"github.com/aws/amazon-cloudwatch-agent/cfg/envconfig"
	"github.com/aws/amazon-cloudwatch-agent/internal/runasuser"
	"github.com/aws/amazon-cloudwatch-agent/internal/util/user"
)

func resolveRunAsUser(configMap map[string]any) (string, error) {
	p, seeded, err := runasuser.Load()
	if err != nil {
		return "", withResetHint(err)
	}
	if seeded {
		if _, err := p.User(); err != nil {
			return "", fmt.Errorf("%w; fix run_as_user in the configuration and apply it with amazon-cloudwatch-agent-ctl as root", err)
		}
		if err := runasuser.Create(p); err != nil {
			log.Printf("W! Unable to record run user: %v", err)
		} else {
			if p.OwnerHint != "" {
				log.Printf("W! The configuration names no non-root run_as_user, but %s belongs to %q, so the agent starts as %q and records it. "+
					"If the agent should run as root, apply your configuration with sudo amazon-cloudwatch-agent-ctl -a fetch-config -c file:<path> (or ssm:<parameter>) -s, "+
					"then -a append-config for any other configuration files.",
					p.OwnerHintFrom, p.OwnerHint, p.OwnerHint)
			} else {
				log.Printf("I! Recorded run user from current configuration")
			}
		}
	}
	recorded, err := p.User()
	if err != nil {
		return "", withResetHint(err)
	}
	cfgUser, _ := user.DetectRunAsUser(configMap)
	if cfgUser == "" {
		cfgUser = "root"
	}
	mismatch := cfgUser != recorded
	if mismatch {
		log.Printf("W! run_as_user in the configuration (%q) differs from the recorded run user (%q). "+
			"The agent runs as %q. To change the run user, apply the configuration as root with amazon-cloudwatch-agent-ctl.",
			cfgUser, recorded, recorded)
	}
	setConfigUserEnv(seeded, mismatch)
	return recorded, nil
}

func withResetHint(err error) error {
	return fmt.Errorf("%w; %s", err, runasuser.ResetHint)
}

func setConfigUserEnv(seeded, mismatch bool) {
	_ = os.Setenv(envconfig.CWAGENT_CONFIG_USER_SEEDED, strconv.FormatBool(seeded))
	if mismatch {
		_ = os.Setenv(envconfig.CWAGENT_CONFIG_USER_MISMATCH, "true")
	} else {
		_ = os.Unsetenv(envconfig.CWAGENT_CONFIG_USER_MISMATCH)
	}
}
