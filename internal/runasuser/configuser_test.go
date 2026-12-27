// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package runasuser

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setup(t *testing.T) (string, string) {
	t.Helper()
	base := t.TempDir()
	priv := filepath.Join(base, "priv")
	etc := filepath.Join(base, "etc")
	require.NoError(t, os.MkdirAll(filepath.Join(etc, "amazon-cloudwatch-agent.d"), 0o755))
	oldDir, oldEtc, oldUID := Dir, EtcDir, rootUID
	Dir, EtcDir, rootUID = priv, etc, os.Getuid()
	t.Cleanup(func() { Dir, EtcDir, rootUID = oldDir, oldEtc, oldUID })
	return priv, etc
}

func writeFrag(t *testing.T, etc, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(etc, "amazon-cloudwatch-agent.d", name), []byte(content), 0o600))
}

func user(t *testing.T, p *ConfigUser) string {
	t.Helper()
	u, err := p.User()
	require.NoError(t, err)
	return u
}

func TestUserFromJSON(t *testing.T) {
	for name, tc := range map[string]struct {
		in      string
		user    string
		has     bool
		wantErr bool
	}{
		"no agent":       {in: `{"metrics":{}}`},
		"agent, no key":  {in: `{"agent":{"region":"x"}}`},
		"cwagent":        {in: `{"agent":{"run_as_user":"cwagent"}}`, user: "cwagent", has: true},
		"explicit root":  {in: `{"agent":{"run_as_user":"root"}}`, user: "root", has: true},
		"not a string":   {in: `{"agent":{"run_as_user":5}}`, wantErr: true},
		"invalid json":   {in: `{"agent":`, wantErr: true},
		"agent not map":  {in: `{"agent":"x"}`},
		"empty string":   {in: `{"agent":{"run_as_user":""}}`, user: "root", has: true},
		"case preserved": {in: `{"agent":{"run_as_user":"CWAgent"}}`, user: "CWAgent", has: true},
	} {
		t.Run(name, func(t *testing.T) {
			u, has, err := UserFromJSON([]byte(tc.in))
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.user, u)
			assert.Equal(t, tc.has, has)
		})
	}
}

func TestApply(t *testing.T) {
	base := New()
	base.Entries[FragmentPrefix+"file_a.json"] = "cwagent"
	base.Entries[LegacyKey] = "cwagent"

	p, err := base.Apply(Op{Action: "default", Fragment: "file_b.json"})
	require.NoError(t, err)
	assert.Equal(t, "root", user(t, p))
	assert.Empty(t, p.Entries)

	p, _ = base.Apply(Op{Action: "default", Fragment: "file_b.json", HasUser: true, User: "svc"})
	assert.Equal(t, map[string]string{FragmentPrefix + "file_b.json": "svc"}, p.Entries)

	p, _ = base.Apply(Op{Action: "append", Fragment: "file_b.json"})
	assert.Equal(t, "cwagent", user(t, p))
	assert.Len(t, p.Entries, 2)

	one := New()
	one.Entries[FragmentPrefix+"file_a.json"] = "cwagent"
	p, _ = one.Apply(Op{Action: "append", Fragment: "file_a.json"})
	assert.Equal(t, "root", user(t, p))

	p, _ = one.Apply(Op{Action: "remove", Fragment: "file_a.json", HasUser: true, User: "ignored"})
	assert.Equal(t, "root", user(t, p))

	p, _ = base.Apply(Op{Action: "remove-all"})
	assert.Equal(t, map[string]string{LegacyKey: "cwagent"}, p.Entries)

	assert.Len(t, base.Entries, 2)

	_, err = base.Apply(Op{Action: "bogus"})
	assert.Error(t, err)
}

func TestUserConflict(t *testing.T) {
	p := New()
	p.Entries["a"] = "x"
	p.Entries["b"] = "y"
	_, err := p.User()
	assert.Error(t, err)
	p.Entries["b"] = "x"
	assert.Equal(t, "x", user(t, p))
}

func TestSeed(t *testing.T) {
	_, etc := setup(t)
	writeFrag(t, etc, "file_a.json", `{"agent":{"run_as_user":"cwagent"}}`)
	writeFrag(t, etc, "file_b.json", `{"logs":{}}`)
	writeFrag(t, etc, "file_c.json.tmp", `{"agent":{"run_as_user":"tmponly"}}`)
	writeFrag(t, etc, "file_d.yaml", `receivers: {}`)
	writeFrag(t, etc, "ssm_noext", `{"agent":{"run_as_user":"cwagent"}}`)
	require.NoError(t, os.Mkdir(filepath.Join(etc, "amazon-cloudwatch-agent.d", "subdir"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(etc, LegacyKey), []byte(`{"agent":{"run_as_user":"cwagent"}}`), 0o600))

	p, err := Seed()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		FragmentPrefix + "file_a.json": "cwagent",
		FragmentPrefix + "ssm_noext":   "cwagent",
		LegacyKey:                      "cwagent",
	}, p.Entries)

	writeFrag(t, etc, "file_e.json", `{"agent":`)
	p, err = Seed()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		FragmentPrefix + "file_a.json": "cwagent",
		LegacyKey:                      "cwagent",
	}, p.Entries)
}

func TestSeedStopsAtUnparsableFragment(t *testing.T) {
	_, etc := setup(t)
	writeFrag(t, etc, "file_a.json", "")
	writeFrag(t, etc, "file_b.json", `{"agent":{"run_as_user":"cwagent"}}`)
	p, err := Seed()
	require.NoError(t, err)
	assert.Empty(t, p.Entries)
	assert.Equal(t, "root", user(t, p))
}

func TestSeedUnparsableLegacyFails(t *testing.T) {
	_, etc := setup(t)
	require.NoError(t, os.WriteFile(filepath.Join(etc, LegacyKey), []byte(`{"agent":`), 0o600))
	_, err := Seed()
	assert.Error(t, err)
}

func TestSeedEmptyIsRoot(t *testing.T) {
	setup(t)
	p, err := Seed()
	require.NoError(t, err)
	assert.Equal(t, "root", user(t, p))
}

func TestReadWriteRoundTrip(t *testing.T) {
	priv, _ := setup(t)
	_, err := Read()
	assert.True(t, errors.Is(err, ErrNotExist))

	p := New()
	p.Entries[FragmentPrefix+"file_a.json"] = "cwagent"
	require.NoError(t, Write(p))
	fi, err := os.Stat(filepath.Join(priv, FileName))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), fi.Mode().Perm())
	di, err := os.Stat(priv)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), di.Mode().Perm())

	got, err := Read()
	require.NoError(t, err)
	assert.Equal(t, p, got)

	p.Entries = map[string]string{}
	require.NoError(t, Write(p))
	got, _ = Read()
	assert.Equal(t, "root", user(t, got))
	ents, _ := os.ReadDir(priv)
	assert.Len(t, ents, 1)
}

func TestCreateOnlyOnce(t *testing.T) {
	setup(t)
	p := New()
	p.Entries["a"] = "cwagent"
	require.NoError(t, Create(p))
	assert.Error(t, Create(New()), "Create must not replace an existing file")
	got, err := Read()
	require.NoError(t, err)
	assert.Equal(t, "cwagent", user(t, got))
}

func TestReadRejectsInvalidFile(t *testing.T) {
	cases := map[string]func(t *testing.T, priv string){
		"empty file": func(t *testing.T, priv string) {
			require.NoError(t, os.WriteFile(filepath.Join(priv, FileName), nil, 0o600))
		},
		"truncated (crash mid-write)": func(t *testing.T, priv string) {
			require.NoError(t, os.WriteFile(filepath.Join(priv, FileName), []byte(`{"version":1,"entries":{"a":"cw`), 0o600))
		},
		"no entries field": func(t *testing.T, priv string) {
			require.NoError(t, os.WriteFile(filepath.Join(priv, FileName), []byte(`{"version":1}`), 0o600))
		},
		"wrong version": func(t *testing.T, priv string) {
			require.NoError(t, os.WriteFile(filepath.Join(priv, FileName), []byte(`{"version":2,"entries":{}}`), 0o600))
		},
		"unknown field": func(t *testing.T, priv string) {
			require.NoError(t, os.WriteFile(filepath.Join(priv, FileName), []byte(`{"version":1,"entries":{},"x":1}`), 0o600))
		},
		"group writable": func(t *testing.T, priv string) {
			require.NoError(t, Write(New()))
			require.NoError(t, os.Chmod(filepath.Join(priv, FileName), 0o664))
		},
		"world writable dir": func(t *testing.T, priv string) {
			require.NoError(t, Write(New()))
			require.NoError(t, os.Chmod(priv, 0o777))
		},
		"non-regular file": func(t *testing.T, priv string) {
			target := filepath.Join(filepath.Dir(priv), "elsewhere")
			require.NoError(t, os.WriteFile(target, []byte(`{"version":1,"entries":{}}`), 0o600))
			require.NoError(t, os.Symlink(target, filepath.Join(priv, FileName)))
		},
		"non-directory": func(t *testing.T, priv string) {
			realDir := priv + ".real"
			require.NoError(t, os.Rename(priv, realDir))
			require.NoError(t, os.Symlink(realDir, priv))
			require.NoError(t, os.WriteFile(filepath.Join(realDir, FileName), []byte(`{"version":1,"entries":{}}`), 0o600))
		},
		"pipe": func(t *testing.T, priv string) {
			require.NoError(t, mkfifo(filepath.Join(priv, FileName)))
		},
	}
	for name, prep := range cases {
		t.Run(name, func(t *testing.T) {
			priv, _ := setup(t)
			require.NoError(t, os.Mkdir(priv, 0o755))
			prep(t, priv)
			_, err := Read()
			require.Error(t, err)
			assert.False(t, errors.Is(err, ErrNotExist), "an invalid file must not look missing (that would re-seed from config): %v", err)
		})
	}
}

func TestReadRejectsWrongOwner(t *testing.T) {
	setup(t)
	require.NoError(t, Write(New()))
	rootUID = os.Getuid() + 1
	_, err := Read()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not owned by root")
}

func TestLoadSeedsWhenMissing(t *testing.T) {
	_, etc := setup(t)
	writeFrag(t, etc, "file_a.json", `{"agent":{"run_as_user":"cwagent"}}`)
	p, seeded, err := Load()
	require.NoError(t, err)
	assert.True(t, seeded)
	assert.Equal(t, "cwagent", user(t, p))

	require.NoError(t, Create(p))
	writeFrag(t, etc, "file_a.json", `{"logs":{}}`)
	p, seeded, err = Load()
	require.NoError(t, err)
	assert.False(t, seeded)
	assert.Equal(t, "cwagent", user(t, p))
}

func TestStageRoundTrip(t *testing.T) {
	setup(t)
	_, err := ReadStaged()
	assert.True(t, errors.Is(err, ErrNotExist))
	require.NoError(t, Stage(Op{Action: "append", Fragment: "file_a.json", HasUser: true, User: "cwagent"}))
	op, err := ReadStaged()
	require.NoError(t, err)
	assert.Equal(t, &Op{Version: 1, Action: "append", Fragment: "file_a.json", HasUser: true, User: "cwagent"}, op)
	require.NoError(t, ClearStaged())
	require.NoError(t, ClearStaged())
	_, err = ReadStaged()
	assert.True(t, errors.Is(err, ErrNotExist))
}

func fakeOwner(t *testing.T, name string) {
	old := lookupOwner
	lookupOwner = func(string) string { return name }
	t.Cleanup(func() { lookupOwner = old })
	fakeDirOwner(t, "")
}

var (
	cwUID      = os.Getuid() + 1
	otherUID   = os.Getuid() + 2
	unnamedUID = os.Getuid() + 3
)

func fakeDirOwner(t *testing.T, name string) {
	old := lookupDirOwner
	lookupDirOwner = func(string) string { return name }
	t.Cleanup(func() { lookupDirOwner = old })
}

func fakeUIDName(t *testing.T, names map[int]string) {
	old := lookupUIDName
	lookupUIDName = func(uid int) string { return names[uid] }
	t.Cleanup(func() { lookupUIDName = old })
}

func writeCaptured(t *testing.T, priv, content string, mode os.FileMode) {
	t.Helper()
	require.NoError(t, os.MkdirAll(priv, 0o755))
	p := filepath.Join(priv, CapturedOwnerName)
	require.NoError(t, os.WriteFile(p, []byte(content), mode))
	require.NoError(t, os.Chmod(p, mode))
}

func TestSeedOwnerHintSources(t *testing.T) {
	fakeUIDName(t, map[int]string{cwUID: "cwagent", otherUID: "other"})
	cw, other, unnamed := strconv.Itoa(cwUID), strconv.Itoa(otherUID), strconv.Itoa(unnamedUID)
	tests := []struct {
		name      string
		dirOwner  string
		captured  string
		mode      os.FileMode
		tomlOwner string
		want      string
	}{
		{"etc/ owned by the run user (a DEB upgrade keeps it)", "cwagent", "", 0, "", "cwagent"},
		{"etc/ reset to root, the captured uid answers (an RPM upgrade)", "", cw, 0, "", "cwagent"},
		{"etc/ reset and nothing captured, the TOML answers", "", "", 0, "cwagent", "cwagent"},
		{"etc/ wins over a captured uid naming someone else", "cwagent", other, 0, "", "cwagent"},
		{"a captured uid wins over the TOML", "", other, 0, "cwagent", "other"},
		{"the TOML was deleted and nothing else knows: root", "", "", 0, "", "root"},
		{"a captured root uid gives no hint", "", "0", 0, "", "root"},
		{"a captured uid with no name gives no hint", "", unnamed, 0, "", "root"},
		{"a captured file that isn't a number gives no hint", "", "cwagent", 0, "", "root"},
		{"a group-writable captured file is refused", "", cw, 0o664, "", "root"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			priv, _ := setup(t)
			fakeDirOwner(t, tc.dirOwner)
			old := lookupOwner
			lookupOwner = func(string) string { return tc.tomlOwner }
			t.Cleanup(func() { lookupOwner = old })
			if tc.captured != "" {
				mode := tc.mode
				if mode == 0 {
					mode = 0o644
				}
				writeCaptured(t, priv, tc.captured+"\n", mode)
			}
			p, err := Seed()
			require.NoError(t, err)
			assert.Equal(t, tc.want, user(t, p))
		})
	}
}

func TestCapturedOwnerRejectsNonRegularFile(t *testing.T) {
	priv, _ := setup(t)
	fakeUIDName(t, map[int]string{cwUID: "cwagent"})
	fakeDirOwner(t, "")
	old := lookupOwner
	lookupOwner = func(string) string { return "" }
	t.Cleanup(func() { lookupOwner = old })

	require.NoError(t, os.MkdirAll(priv, 0o755))
	target := filepath.Join(t.TempDir(), "elsewhere")
	require.NoError(t, os.WriteFile(target, []byte(strconv.Itoa(cwUID)+"\n"), 0o600))
	require.NoError(t, os.Symlink(target, filepath.Join(priv, CapturedOwnerName)))

	p, err := Seed()
	require.NoError(t, err)
	assert.Equal(t, "root", user(t, p))
}

func TestSeedOwnerHint(t *testing.T) {
	_, etc := setup(t)

	t.Run("no key and TOML owned by cwagent gives cwagent", func(t *testing.T) {
		fakeOwner(t, "cwagent")
		p, err := Seed()
		require.NoError(t, err)
		assert.Equal(t, "cwagent", user(t, p))
	})
	t.Run("no key and TOML owned by root gives root", func(t *testing.T) {
		fakeOwner(t, "")
		p, err := Seed()
		require.NoError(t, err)
		assert.Equal(t, "root", user(t, p))
	})
	t.Run("explicit root with TOML owned by cwagent gives cwagent", func(t *testing.T) {
		fakeOwner(t, "cwagent")
		writeFrag(t, etc, "file_r.json", `{"agent":{"run_as_user":"root"}}`)
		p, err := Seed()
		require.NoError(t, err)
		assert.Equal(t, "cwagent", user(t, p))
	})
	t.Run("empty run_as_user with TOML owned by cwagent gives cwagent", func(t *testing.T) {
		fakeOwner(t, "cwagent")
		writeFrag(t, etc, "file_r.json", `{"agent":{"run_as_user":""}}`)
		p, err := Seed()
		require.NoError(t, err)
		assert.Equal(t, "cwagent", user(t, p))
	})
	t.Run("empty and explicit root together do not conflict", func(t *testing.T) {
		fakeOwner(t, "")
		writeFrag(t, etc, "file_r.json", `{"agent":{"run_as_user":"root"}}`)
		writeFrag(t, etc, "file_e.json", `{"agent":{"run_as_user":""}}`)
		t.Cleanup(func() { _ = os.Remove(filepath.Join(etc, "amazon-cloudwatch-agent.d", "file_e.json")) })
		p, err := Seed()
		require.NoError(t, err)
		assert.Equal(t, "root", user(t, p))
	})
	t.Run("config names a user, the owner is ignored", func(t *testing.T) {
		fakeOwner(t, "someoneelse")
		writeFrag(t, etc, "file_r.json", `{"agent":{"run_as_user":"cwagent"}}`)
		p, err := Seed()
		require.NoError(t, err)
		assert.Equal(t, "cwagent", user(t, p))
		assert.Empty(t, p.OwnerHint)
	})
}

func TestOwnerHintLifecycle(t *testing.T) {
	setup(t)
	p := New()
	p.OwnerHint = "cwagent"

	app, err := p.Apply(Op{Action: "append", Fragment: "f.json"})
	require.NoError(t, err)
	assert.Equal(t, "cwagent", user(t, app), "append of a fragment without the key keeps the hint")

	def, err := p.Apply(Op{Action: "default", Fragment: "f.json"})
	require.NoError(t, err)
	assert.Equal(t, "root", user(t, def), "fetch-config replaces everything, including the hint")

	all, err := p.Apply(Op{Action: "remove-all"})
	require.NoError(t, err)
	assert.Equal(t, "root", user(t, all))

	withUser, err := p.Apply(Op{Action: "append", Fragment: "g.json", HasUser: true, User: "other"})
	require.NoError(t, err)
	assert.Equal(t, "other", user(t, withUser), "an explicit non-root user beats the hint")

	require.NoError(t, Write(p))
	got, err := Read()
	require.NoError(t, err)
	assert.Equal(t, "cwagent", user(t, got))
}

func TestOwnerHintClearedWhenRootChangesRunAsUser(t *testing.T) {
	setup(t)
	o3 := func() *ConfigUser {
		return &ConfigUser{Version: formatVersion, Entries: map[string]string{FragmentPrefix + "file_a.json": "root"}, OwnerHint: "cwagent"}
	}
	o2 := func() *ConfigUser {
		return &ConfigUser{Version: formatVersion, Entries: map[string]string{}, OwnerHint: "cwagent"}
	}
	tests := []struct {
		name     string
		rec      func() *ConfigUser
		op       Op
		wantUser string
		wantHint string
	}{
		{"O3 remove the file that has the entry", o3, Op{Action: "remove", Fragment: "file_a.json"}, "root", ""},
		{"O3 re-append that file without the key", o3, Op{Action: "append", Fragment: "file_a.json"}, "root", ""},
		{"O3 append another file with root", o3, Op{Action: "append", Fragment: "file_b.json", HasUser: true, User: "root"}, "root", ""},
		{"O3 remove a file that never set it", o3, Op{Action: "remove", Fragment: "file_b.json"}, "cwagent", "cwagent"},
		{"O3 append a file without the key", o3, Op{Action: "append", Fragment: "file_b.json"}, "cwagent", "cwagent"},
		{"O2 remove a file with no entry", o2, Op{Action: "remove", Fragment: "file_a.json"}, "cwagent", "cwagent"},
		{"O2 append a file without the key", o2, Op{Action: "append", Fragment: "file_a.json"}, "cwagent", "cwagent"},
		{"O2 append a file with root", o2, Op{Action: "append", Fragment: "file_b.json", HasUser: true, User: "root"}, "root", ""},
		{"O2 append a file with cwagent", o2, Op{Action: "append", Fragment: "file_a.json", HasUser: true, User: "cwagent"}, "cwagent", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.rec().Apply(tc.op)
			require.NoError(t, err)
			assert.Equal(t, tc.wantUser, user(t, got))
			assert.Equal(t, tc.wantHint, got.OwnerHint)
		})
	}

	withCW, err := o2().Apply(Op{Action: "append", Fragment: "file_a.json", HasUser: true, User: "cwagent"})
	require.NoError(t, err)
	gone, err := withCW.Apply(Op{Action: "remove", Fragment: "file_a.json"})
	require.NoError(t, err)
	assert.Equal(t, "root", user(t, gone))
	assert.Empty(t, gone.OwnerHint)
}

func TestEnsureDirResetsMode(t *testing.T) {
	priv, _ := setup(t)
	require.NoError(t, Write(New()))
	require.NoError(t, os.Chmod(priv, 0o777))
	_, err := Read()
	require.Error(t, err, "the launcher must refuse a world-writable priv/")

	require.NoError(t, Write(New()))
	fi, err := os.Stat(priv)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), fi.Mode().Perm())
	_, err = Read()
	require.NoError(t, err)
}

func TestEnsureDirRequiresRealDirectory(t *testing.T) {
	priv, _ := setup(t)
	realDir := priv + ".real"
	require.NoError(t, os.Mkdir(realDir, 0o755))
	require.NoError(t, os.Chmod(realDir, 0o777))
	require.NoError(t, os.Symlink(realDir, priv))
	require.Error(t, Write(New()), "a non-regular priv/ is rejected")
	fi, err := os.Stat(realDir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o777), fi.Mode().Perm(), "the target must not be touched")
}

func mkfifo(path string) error { return syscall.Mkfifo(path, 0o644) }

func TestCreateRemovesCapturedOwner(t *testing.T) {
	priv, _ := setup(t)
	writeCaptured(t, priv, "1001\n", 0o644)
	captured := filepath.Join(priv, CapturedOwnerName)
	require.FileExists(t, captured)

	require.NoError(t, Create(New()))
	assert.NoFileExists(t, captured, "the capture must not outlive the record")
}

func TestCreateFailureRemovesFile(t *testing.T) {
	priv, _ := setup(t)
	writeCaptured(t, priv, "1001\n", 0o644)
	old := afterCreateOpen
	afterCreateOpen = func(f *os.File) { f.Close() }
	t.Cleanup(func() { afterCreateOpen = old })

	assert.Error(t, Create(New()))
	_, err := Read()
	assert.True(t, errors.Is(err, ErrNotExist), "a failed Create must leave no record: %v", err)
	assert.FileExists(t, filepath.Join(priv, CapturedOwnerName))
}

func TestWriteRemovesCapturedOwner(t *testing.T) {
	priv, _ := setup(t)
	writeCaptured(t, priv, "1001\n", 0o644)
	captured := filepath.Join(priv, CapturedOwnerName)
	require.FileExists(t, captured)

	require.NoError(t, Write(New()))
	assert.NoFileExists(t, captured, "the capture must not outlive the record")
}

func TestWriteWithoutCapturedOwner(t *testing.T) {
	priv, _ := setup(t)
	require.NoError(t, Write(New()))
	assert.NoFileExists(t, filepath.Join(priv, CapturedOwnerName))
}

func TestSeedOwnerHintFrom(t *testing.T) {
	fakeUIDName(t, map[int]string{cwUID: "cwagent"})
	tests := []struct {
		name      string
		dirOwner  string
		captured  string
		tomlOwner string
		from      string
	}{
		{"etc/ answers", "cwagent", "", "", "etc"},
		{"the capture answers and is reported as etc/", "", strconv.Itoa(cwUID), "", "etc"},
		{"the TOML answers", "", "", "cwagent", "toml"},
		{"nothing answers", "", "", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			priv, etc := setup(t)
			fakeDirOwner(t, tc.dirOwner)
			old := lookupOwner
			lookupOwner = func(string) string { return tc.tomlOwner }
			t.Cleanup(func() { lookupOwner = old })
			if tc.captured != "" {
				writeCaptured(t, priv, tc.captured+"\n", 0o644)
			}
			p, err := Seed()
			require.NoError(t, err)
			want := map[string]string{"": "", "etc": etc, "toml": filepath.Join(etc, TomlName)}[tc.from]
			assert.Equal(t, want, p.OwnerHintFrom)
		})
	}
}
