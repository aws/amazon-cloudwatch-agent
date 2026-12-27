// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build windows

package downloader

func stageUser(_, _, _ string) error { return nil }

func RunUserAction(_ string) error { return nil }
