// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package logfile

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/influxdata/telegraf/testutil"
	"github.com/stretchr/testify/require"

	"github.com/aws/amazon-cloudwatch-agent/internal/fileopen"
)

func BenchmarkDiscoveryPass(b *testing.B) {
	for _, cold := range []bool{false, true} {
		for _, links := range []bool{false, true} {
			for _, mode := range []string{"baseline", "trusted", "never"} {
				b.Run(fmt.Sprintf("cold=%t/links=%t/mode=%s", cold, links, mode), func(b *testing.B) {
					dir, err := filepath.EvalSymlinks(b.TempDir())
					require.NoError(b, err)
					logs := filepath.Join(dir, "logs")
					realDir := filepath.Join(dir, "real")
					require.NoError(b, os.MkdirAll(logs, 0o755))
					require.NoError(b, os.MkdirAll(realDir, 0o755))
					for i := 0; i < 1000; i++ {
						target := filepath.Join(realDir, fmt.Sprintf("app-%04d.log", i))
						require.NoError(b, os.WriteFile(target, []byte("x\n"), 0o600))
						name := filepath.Join(logs, fmt.Sprintf("app-%04d.log", i))
						if links {
							require.NoError(b, os.Symlink(target, name))
						} else {
							require.NoError(b, os.Rename(target, name))
						}
					}
					plugin := NewLogFile()
					plugin.Log = testutil.Logger{}
					policy := mode
					if mode == "baseline" {
						policy = ""
					}
					config := &FileConfig{FilePath: filepath.Join(logs, "*.log"), FollowSymlinks: policy}
					require.NoError(b, config.init())
					b.ResetTimer()
					for i := 0; i < b.N; i++ {
						if cold {
							plugin.links = nil
						}
						plugin.linkPolicy().startPass()
						if mode == "baseline" {
							plugin.links.check = func(string, fileopen.Mode) error { return nil }
						}
						if _, err := plugin.getTargetFiles(config); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		}
	}
}
