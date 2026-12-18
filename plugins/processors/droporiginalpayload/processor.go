// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package droporiginalpayload

import (
	"context"

	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/pprofile"
)

func processProfiles(_ context.Context, pd pprofile.Profiles) (pprofile.Profiles, error) {
	for _, rp := range pd.ResourceProfiles().All() {
		for _, sp := range rp.ScopeProfiles().All() {
			for _, profile := range sp.Profiles().All() {
				// The proto requires both fields to be set or unset together.
				pcommon.NewByteSlice().MoveTo(profile.OriginalPayload())
				profile.SetOriginalPayloadFormat("")
			}
		}
	}
	return pd, nil
}
