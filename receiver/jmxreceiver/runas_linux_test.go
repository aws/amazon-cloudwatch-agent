// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux

package jmxreceiver

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/receiver/receivertest"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver/internal/metadata"
	"github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver/internal/subprocess"
)

func TestSubprocessCredential(t *testing.T) {
	cwagent := &user.User{Username: "cwagent", Uid: "990", Gid: "991"}
	nobody := &user.User{Username: "nobody", Uid: "99", Gid: "99"}
	rootAlias := &user.User{Username: "cwagent", Uid: "0", Gid: "0"}

	tests := []struct {
		name  string
		euid  int
		users map[string]*user.User
		want  *subprocess.Credential
	}{
		{
			name:  "not root keeps the collector user",
			euid:  1000,
			users: map[string]*user.User{"cwagent": cwagent, "nobody": nobody},
			want:  nil,
		},
		{
			name:  "root uses cwagent",
			euid:  0,
			users: map[string]*user.User{"cwagent": cwagent, "nobody": nobody},
			want:  &subprocess.Credential{UID: 990, GID: 991},
		},
		{
			name:  "root without cwagent uses nobody",
			euid:  0,
			users: map[string]*user.User{"nobody": nobody},
			want:  &subprocess.Credential{UID: 99, GID: 99},
		},
		{
			name:  "root never uses a user with uid 0",
			euid:  0,
			users: map[string]*user.User{"cwagent": rootAlias, "nobody": nobody},
			want:  &subprocess.Credential{UID: 99, GID: 99},
		},
		{
			name:  "root without any known user uses the overflow ids",
			euid:  0,
			users: map[string]*user.User{},
			want:  &subprocess.Credential{UID: overflowID, GID: overflowID},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origEuid, origLookup := geteuid, lookupUser
			t.Cleanup(func() { geteuid, lookupUser = origEuid, origLookup })
			geteuid = func() int { return tt.euid }
			lookupUser = func(name string) (*user.User, error) {
				if u, ok := tt.users[name]; ok {
					return u, nil
				}
				return nil, user.UnknownUserError(name)
			}

			got := subprocessCredential(zap.NewNop())
			if tt.want == nil {
				require.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			require.Equal(t, tt.want.UID, got.UID)
			require.Equal(t, tt.want.GID, got.GID)
			require.NotContains(t, got.Groups, uint32(0))
		})
	}
}

func TestToCredentialIncludesSupplementaryGroups(t *testing.T) {
	current, err := user.Current()
	require.NoError(t, err)
	if current.Uid == "0" {
		t.Skip("toCredential rejects uid 0")
	}
	groupIDs, err := current.GroupIds()
	if err != nil {
		t.Skipf("group ids unavailable: %v", err)
	}

	credential, err := toCredential(current)
	require.NoError(t, err)
	uid, _ := strconv.ParseUint(current.Uid, 10, 32)
	require.Equal(t, uint32(uid), credential.UID)
	for _, g := range groupIDs {
		id, err := strconv.ParseUint(g, 10, 32)
		require.NoError(t, err)
		if id != 0 {
			require.Contains(t, credential.Groups, uint32(id))
		}
	}
}

func TestToCredentialRejectsInvalidIDs(t *testing.T) {
	_, err := toCredential(&user.User{Username: "x", Uid: "abc", Gid: "1"})
	require.Error(t, err)
	_, err = toCredential(&user.User{Username: "x", Uid: "1", Gid: "-1"})
	require.Error(t, err)
	_, err = toCredential(&user.User{Username: "x", Uid: "5", Gid: "0"})
	require.Error(t, err)
	_, err = toCredential(&user.User{Username: "x", Uid: "2147483648", Gid: "5"})
	require.Error(t, err)

	credential, err := toCredential(&user.User{Username: "x", Uid: "2147483647", Gid: "5"})
	require.NoError(t, err)
	require.Equal(t, uint32(2147483647), credential.UID)
}

func TestReadableBy(t *testing.T) {
	credential := &subprocess.Credential{UID: 10, GID: 20, Groups: []uint32{20, 30}}
	tests := []struct {
		name     string
		perm     os.FileMode
		uid, gid uint32
		want     bool
	}{
		{"owner read", 0o400, 10, 99, true},
		{"owner without read ignores group and other bits", 0o044, 10, 20, false},
		{"primary group read", 0o040, 99, 20, true},
		{"supplementary group read", 0o040, 99, 30, true},
		{"group without read ignores other bits", 0o004, 99, 30, false},
		{"other read", 0o004, 99, 99, true},
		{"root-only file", 0o600, 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, readableBy(tt.perm, tt.uid, tt.gid, credential))
		})
	}
}

func TestWarnIfUnreadable(t *testing.T) {
	dir := t.TempDir()
	private := filepath.Join(dir, "keystore.jks")
	require.NoError(t, os.WriteFile(private, []byte("x"), 0o600))
	public := filepath.Join(dir, "truststore.jks")
	require.NoError(t, os.WriteFile(public, []byte("x"), 0o600))
	require.NoError(t, os.Chmod(public, 0o644)) //nolint:gosec // the test needs a world-readable file
	files := map[string]string{
		"keystore_path":   private,
		"truststore_path": public,
		"jar_path":        filepath.Join(dir, "missing.jar"),
		"empty":           "",
	}

	core, logs := observer.New(zap.WarnLevel)
	warnIfUnreadable(zap.New(core), nil, files)
	require.Zero(t, logs.Len())

	info, err := os.Stat(private)
	require.NoError(t, err)
	uid, gid := fileOwner(t, info)
	other := &subprocess.Credential{UID: uid + 1, GID: gid + 1}
	warnIfUnreadable(zap.New(core), other, files)
	require.Equal(t, 1, logs.Len())
	require.Equal(t, "keystore_path", logs.All()[0].ContextMap()["field"])

	core, logs = observer.New(zap.WarnLevel)
	owner := &subprocess.Credential{UID: uid, GID: gid}
	warnIfUnreadable(zap.New(core), owner, files)
	require.Zero(t, logs.Len())
}

func TestStartChownsConfigFileToSubprocessUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("changing the config file owner needs root")
	}
	origLookup := lookupUser
	t.Cleanup(func() { lookupUser = origLookup })
	lookupUser = func(string) (*user.User, error) { return nil, errors.New("no users") }

	receiver := newTestReceiver(t)
	require.NoError(t, receiver.Start(t.Context(), nopHost()))
	t.Cleanup(func() { require.NoError(t, receiver.Shutdown(t.Context())) })

	info, err := os.Stat(receiver.configFile)
	require.NoError(t, err)
	uid, gid := fileOwner(t, info)
	require.Equal(t, uint32(overflowID), uid)
	require.Equal(t, uint32(overflowID), gid)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func newTestReceiver(t *testing.T) *jmxMetricReceiver {
	t.Helper()
	config := &Config{
		Endpoint:           "service:jmx:protocol:sap",
		OTLPExporterConfig: otlpExporterConfig{Endpoint: getAvailableLocalAddress(t)},
	}
	return newJMXMetricReceiver(receivertest.NewNopSettings(metadata.Type), config, consumertest.NewNop())
}

func nopHost() component.Host {
	return componenttest.NewNopHost()
}

func fileOwner(t *testing.T, info os.FileInfo) (uint32, uint32) {
	t.Helper()
	st, ok := info.Sys().(*syscall.Stat_t)
	require.True(t, ok)
	return st.Uid, st.Gid
}
