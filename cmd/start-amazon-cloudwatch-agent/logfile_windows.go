// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build windows

package main

import (
	"io"

	"gopkg.in/natefinch/lumberjack.v2"

	"github.com/aws/amazon-cloudwatch-agent/tool/paths"
)

func openLauncherLog() io.WriteCloser {
	return &lumberjack.Logger{
		Filename:   paths.AgentLogFilePath,
		MaxSize:    100,
		MaxBackups: 5,
		MaxAge:     7,
		Compress:   true,
	}
}
