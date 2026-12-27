// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package collect_list

import (
	"github.com/aws/amazon-cloudwatch-agent/translator"
)

const FollowSymlinksSectionKey = "follow_symlinks"

type FollowSymlinks struct {
}

func (r *FollowSymlinks) ApplyRule(input interface{}) (string, interface{}) {
	_, val := translator.DefaultCase(FollowSymlinksSectionKey, "", input)
	value, ok := val.(string)
	if !ok || value == "" {
		return "", nil
	}
	return FollowSymlinksSectionKey, value
}

func init() {
	RegisterRule(FollowSymlinksSectionKey, []Rule{new(FollowSymlinks)})
}
