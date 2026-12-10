// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package downloader

import (
	"fmt"
	"os"

	"github.com/aws/amazon-cloudwatch-agent/internal/util/translatedconfig"
	"github.com/aws/amazon-cloudwatch-agent/tool/paths"
)

const generatedMode os.FileMode = 0o660

var generatedPaths = func() []string { return []string{paths.TomlConfigPath, paths.YamlConfigPath} }

func ChmodGenerated() error {
	for _, p := range generatedPaths() {
		if err := translatedconfig.AddMode(p, generatedMode); err != nil {
			return fmt.Errorf("unable to set the mode of %s: %w", p, err)
		}
	}
	return nil
}
