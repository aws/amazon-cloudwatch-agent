// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/influxdata/telegraf/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadTomlConfigIntoAgentRemoteSchemeAnyCase(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[agent]\n  interval = \"60s\"\n"))
	}))
	t.Cleanup(srv.Close)

	old := *fTomlConfig
	t.Cleanup(func() { *fTomlConfig = old })
	for _, u := range []string{srv.URL, "HTTP" + strings.TrimPrefix(srv.URL, "http")} {
		t.Run(u, func(t *testing.T) {
			*fTomlConfig = u
			require.NoError(t, loadTomlConfigIntoAgent(config.NewConfig()))
		})
	}

	assert.True(t, remoteConfigRe.MatchString("Https://example.com/x.toml"))
	assert.False(t, remoteConfigRe.MatchString("/opt/aws/amazon-cloudwatch-agent/etc/amazon-cloudwatch-agent.toml"))
}
