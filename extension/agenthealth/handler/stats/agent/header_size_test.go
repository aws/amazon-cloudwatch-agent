// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package agent

import (
	"math"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const maxAgentStatsHeaderLen = 600

func TestWorstCaseHeaderSize(t *testing.T) {
	stats := Stats{
		CPUPercent:                aws.Float64(-math.MaxFloat64),
		MemoryBytes:               aws.Uint64(math.MaxUint64),
		FileDescriptorCount:       aws.Int32(math.MinInt32),
		ThreadCount:               aws.Int32(math.MinInt32),
		LatencyMillis:             aws.Int64(math.MinInt64),
		PayloadBytes:              aws.Int(math.MinInt),
		StatusCode:                aws.Int(math.MinInt),
		SharedConfigFallback:      aws.Int(1),
		AppSignals:                aws.Int(1),
		EnhancedContainerInsights: aws.Int(1),
		RunningInContainer:        aws.Int(1),
		RegionType:                aws.String("ACJ"),
		Mode:                      aws.String("OP"),
		EntityRejected:            aws.Int(1),
		SymlinkDenied:             aws.Int(1),
		HardlinkSuspect:           aws.Int(1),
		ConfigUserMismatch:        aws.Int(1),
		StatusCodes: map[string][5]int{
			"dci": {math.MaxInt32, math.MaxInt32, math.MaxInt32, math.MaxInt32, math.MaxInt32},
		},
	}
	header, err := stats.Marshal()
	require.NoError(t, err)
	assert.Contains(t, header, `"sld":1`)
	assert.Contains(t, header, `"hls":1`)
	assert.Contains(t, header, `"cum":1`)
	assert.Less(t, len(header), maxAgentStatsHeaderLen, header)
}
