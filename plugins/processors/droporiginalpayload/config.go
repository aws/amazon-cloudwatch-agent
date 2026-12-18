// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package droporiginalpayload

import "go.opentelemetry.io/collector/component"

type Config struct{}

var _ component.Config = (*Config)(nil)
