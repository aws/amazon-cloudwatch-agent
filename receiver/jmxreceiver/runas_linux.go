// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux

package jmxreceiver // import "github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver"

import (
	"fmt"
	"os"
	"os/user"
	"strconv"
	"syscall"

	"go.uber.org/zap"

	"github.com/aws/amazon-cloudwatch-agent/receiver/jmxreceiver/internal/subprocess"
)

// subprocessUsers are tried in order for the JMX subprocess when the collector runs as root.
// The agent packages create cwagent; nobody exists on most distributions.
var subprocessUsers = []string{"cwagent", "nobody"}

// overflowID is the kernel's default overflow UID and GID. It is used when no user in
// subprocessUsers resolves, for example in a container image without /etc/passwd.
const overflowID = 65534

var (
	geteuid    = os.Geteuid
	lookupUser = user.Lookup
)

// subprocessCredential returns the credential the JMX subprocess runs as, or nil to run it as
// the collector's user. The subprocess reads its configuration and connects to the JMX endpoint
// and the local OTLP receiver, none of which needs root, so a root collector runs it as an
// unprivileged user.
func subprocessCredential(logger *zap.Logger) *subprocess.Credential {
	if geteuid() != 0 {
		return nil
	}
	for _, name := range subprocessUsers {
		u, err := lookupUser(name)
		if err != nil {
			continue
		}
		credential, err := toCredential(u)
		if err != nil {
			logger.Warn("Skipping user for the JMX subprocess", zap.String("user", name), zap.Error(err))
			continue
		}
		logger.Info("Running the JMX subprocess as a non-root user",
			zap.String("user", name), zap.Uint32("uid", credential.UID), zap.Uint32("gid", credential.GID))
		return credential
	}
	logger.Info("Running the JMX subprocess as the overflow user and group",
		zap.Uint32("uid", overflowID), zap.Uint32("gid", overflowID))
	return &subprocess.Credential{UID: overflowID, GID: overflowID}
}

func toCredential(u *user.User) (*subprocess.Credential, error) {
	uid, err := parseID(u.Uid)
	if err != nil {
		return nil, fmt.Errorf("invalid uid %q: %w", u.Uid, err)
	}
	gid, err := parseID(u.Gid)
	if err != nil {
		return nil, fmt.Errorf("invalid gid %q: %w", u.Gid, err)
	}
	if uid == 0 || gid == 0 {
		return nil, fmt.Errorf("user %q has uid %d and gid %d", u.Username, uid, gid)
	}
	credential := &subprocess.Credential{UID: uid, GID: gid}
	// Without supplementary groups the subprocess still runs, with only the primary group.
	groupIDs, err := u.GroupIds()
	if err != nil {
		return credential, nil
	}
	for _, g := range groupIDs {
		id, err := parseID(g)
		if err != nil || id == 0 {
			continue
		}
		credential.Groups = append(credential.Groups, id)
	}
	return credential, nil
}

// parseID parses a user or group ID. It accepts only IDs from 0 to math.MaxInt32, so the ID
// also fits the int that os.Chown takes on every platform.
func parseID(s string) (uint32, error) {
	id, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		return 0, err
	}
	if id < 0 {
		return 0, fmt.Errorf("negative id %d", id)
	}
	return uint32(id), nil
}

// warnIfUnreadable logs a warning for each file the subprocess opens that the credential cannot
// read, judged from the owner, group and permission bits. Access control lists are not checked.
func warnIfUnreadable(logger *zap.Logger, credential *subprocess.Credential, files map[string]string) {
	if credential == nil {
		return
	}
	for field, path := range files {
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || readableBy(info.Mode().Perm(), st.Uid, st.Gid, credential) {
			continue
		}
		logger.Warn("The JMX subprocess runs as a non-root user that may not be able to read this file. Grant that user read access.",
			zap.String("field", field), zap.String("path", path), zap.Uint32("uid", credential.UID))
	}
}

func readableBy(perm os.FileMode, ownerUID, ownerGID uint32, credential *subprocess.Credential) bool {
	if ownerUID == credential.UID {
		return perm&0o400 != 0
	}
	if ownerGID == credential.GID {
		return perm&0o040 != 0
	}
	for _, g := range credential.Groups {
		if g == ownerGID {
			return perm&0o040 != 0
		}
	}
	return perm&0o004 != 0
}
