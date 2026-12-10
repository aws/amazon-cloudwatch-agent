// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

package fileopen

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseMode(t *testing.T) {
	for value, want := range map[string]Mode{
		"":         Trusted,
		"trusted":  Trusted,
		" Never ":  Never,
		"never":    Never,
		"TRUSTED ": Trusted,
	} {
		got, err := ParseMode(value)
		assert.NoError(t, err, value)
		assert.Equal(t, want, got, value)
		assert.Equal(t, want, mustParse(t, got.String()))
	}
	_, err := ParseMode("always")
	assert.Error(t, err)
}

func mustParse(t *testing.T, value string) Mode {
	t.Helper()
	m, err := ParseMode(value)
	assert.NoError(t, err)
	return m
}

func TestRefusedError(t *testing.T) {
	cause := errors.New("no such user")
	err := refused("/var/log/app.log", ReasonCheckFailed, 1000, cause)
	assert.ErrorIs(t, err, ErrRefused)
	assert.ErrorIs(t, err, cause)
	assert.Equal(t, "refused to open /var/log/app.log: access check for the link owner failed (link owner uid 1000): no such user", err.Error())
	assert.Equal(t, "refused to open /a: links are not followed", refused("/a", ReasonNever, -1, nil).Error())
}
