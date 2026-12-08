// Copyright Amazon.com, Inc. or its affiliates. All Rights Reserved.
// SPDX-License-Identifier: MIT

//go:build linux || darwin

package runasuser

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	FileName   = "run-as-user"
	StagedName = "run-as-user.staged"

	LegacyKey         = "amazon-cloudwatch-agent.json"
	TomlName          = "amazon-cloudwatch-agent.toml"
	FragmentPrefix    = "amazon-cloudwatch-agent.d/"
	CapturedOwnerName = "etc-owner"

	formatVersion = 1
	maxFileSize   = 1 << 16
	rootUser      = "root"
)

var (
	Dir    = "/opt/aws/amazon-cloudwatch-agent/priv"
	EtcDir = "/opt/aws/amazon-cloudwatch-agent/etc"

	rootUID = 0
)

var ErrNotExist = fs.ErrNotExist

const ResetHint = "to reset it, re-apply your configuration as root with " +
	"amazon-cloudwatch-agent-ctl -a fetch-config -c file:<path> (or ssm:<parameter>) -s, " +
	"then -a append-config for any other configuration files"

type ConfigUser struct {
	Version       int               `json:"version"`
	Entries       map[string]string `json:"entries"`
	OwnerHint     string            `json:"owner_hint,omitempty"`
	OwnerHintFrom string            `json:"-"`
}

type Op struct {
	Version  int    `json:"version"`
	Action   string `json:"action"`
	Fragment string `json:"fragment"`
	HasUser  bool   `json:"has_user"`
	User     string `json:"user,omitempty"`
}

func New() *ConfigUser { return &ConfigUser{Version: formatVersion, Entries: map[string]string{}} }

func (p *ConfigUser) User() (string, error) {
	vals := map[string]struct{}{}
	for _, v := range p.Entries {
		vals[v] = struct{}{}
	}
	switch len(vals) {
	case 0:
		return p.fallbackUser(), nil
	case 1:
		for v := range vals {
			if v == rootUser {
				return p.fallbackUser(), nil
			}
			return v, nil
		}
	}
	keys := make([]string, 0, len(vals))
	for v := range vals {
		keys = append(keys, v)
	}
	sort.Strings(keys)
	return "", fmt.Errorf("run-as-user file has conflicting users %v", keys)
}

func (p *ConfigUser) fallbackUser() string {
	if p.OwnerHint != "" {
		return p.OwnerHint
	}
	return rootUser
}

func (p *ConfigUser) Apply(op Op) (*ConfigUser, error) {
	out := New()
	switch op.Action {
	case "default":
	case "append", "remove":
		for k, v := range p.Entries {
			out.Entries[k] = v
		}
		out.OwnerHint = p.OwnerHint
	case "remove-all":
		if v, ok := p.Entries[LegacyKey]; ok {
			out.Entries[LegacyKey] = v
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unknown run user action %q", op.Action)
	}
	key := FragmentPrefix + op.Fragment
	_, hadEntry := out.Entries[key]
	delete(out.Entries, key)
	setsUser := op.Action != "remove" && op.HasUser
	if setsUser {
		out.Entries[key] = op.User
	}
	if hadEntry || setsUser {
		out.OwnerHint = ""
	}
	return out, nil
}

func UserFromJSON(content []byte) (string, bool, error) {
	var m map[string]any
	if err := json.Unmarshal(content, &m); err != nil {
		return "", false, fmt.Errorf("unable to parse json: %w", err)
	}
	agent, ok := m["agent"].(map[string]any)
	if !ok {
		return "", false, nil
	}
	v, ok := agent["run_as_user"]
	if !ok {
		return "", false, nil
	}
	s, ok := v.(string)
	if !ok {
		return "", false, fmt.Errorf("run_as_user is not a string: %v", v)
	}
	if s == "" {
		s = rootUser
	}
	return s, true, nil
}

func Seed() (*ConfigUser, error) {
	p, err := seedFromConfig()
	if err != nil {
		return nil, err
	}
	if u, err := p.User(); err == nil && u == rootUser {
		p.OwnerHint, p.OwnerHintFrom = seedOwnerHint()
	}
	return p, nil
}

func seedOwnerHint() (string, string) {
	if u := lookupDirOwner(EtcDir); u != "" {
		return u, EtcDir
	}
	if u := capturedOwner(); u != "" {
		return u, EtcDir
	}
	toml := filepath.Join(EtcDir, TomlName)
	if u := lookupOwner(toml); u != "" {
		return u, toml
	}
	return "", ""
}

func capturedOwner() string {
	if err := checkDir(); err != nil {
		return ""
	}
	path := filepath.Join(Dir, CapturedOwnerName)
	f, err := os.OpenFile(path, oReadFlags, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	if err := checkRootOwned(path, fi); err != nil {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil {
		return ""
	}
	uid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || uid == rootUID {
		return ""
	}
	return lookupUIDName(uid)
}

func seedFromConfig() (*ConfigUser, error) {
	p := New()
	legacy := filepath.Join(EtcDir, LegacyKey)
	if b, err := os.ReadFile(legacy); err == nil {
		if u, has, err := UserFromJSON(b); err != nil {
			return nil, fmt.Errorf("%s: %w", legacy, err)
		} else if has {
			p.Entries[LegacyKey] = u
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	dDir := filepath.Join(EtcDir, "amazon-cloudwatch-agent.d")
	entries, err := os.ReadDir(dDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return p, nil
		}
		return nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".tmp") || strings.HasSuffix(name, ".yaml") {
			continue
		}
		path := filepath.Join(dDir, name)
		st, err := os.Stat(path)
		if err != nil || st.IsDir() {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			log.Printf("W! Ignoring %s and the configuration files after it while recording the run user: %v", path, err)
			break
		}
		u, has, err := UserFromJSON(b)
		if err != nil {
			log.Printf("W! Ignoring %s and the configuration files after it while recording the run user: %v", path, err)
			break
		}
		if has {
			p.Entries[FragmentPrefix+name] = u
		}
	}
	return p, nil
}

func checkRootOwned(path string, fi os.FileInfo) error {
	if uid, ok := fileUID(fi); !ok || uid != rootUID {
		return fmt.Errorf("%s is not owned by root", path)
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("%s is writable by group or others (%v)", path, fi.Mode().Perm())
	}
	return nil
}

func checkDir() error {
	fi, err := os.Lstat(Dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", Dir)
	}
	return checkRootOwned(Dir, fi)
}

func readJSONFile(name string, v any) error {
	if err := checkDir(); err != nil {
		return err
	}
	path := filepath.Join(Dir, name)
	f, err := os.OpenFile(path, oReadFlags, 0)
	if err != nil {
		if isSymlinkErr(err) {
			return fmt.Errorf("%s is a symlink", path)
		}
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	if err := checkRootOwned(path, fi); err != nil {
		return err
	}
	b, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return err
	}
	if len(b) > maxFileSize {
		return fmt.Errorf("%s is too large", path)
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s is not valid: %w", path, err)
	}
	return nil
}

func Read() (*ConfigUser, error) {
	p := &ConfigUser{}
	if err := readJSONFile(FileName, p); err != nil {
		return nil, err
	}
	if p.Version != formatVersion || p.Entries == nil {
		return nil, fmt.Errorf("%s has unsupported content", filepath.Join(Dir, FileName))
	}
	return p, nil
}

func ensureDir() error {
	if err := os.Mkdir(Dir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if fi, err := os.Lstat(Dir); err == nil && fi.IsDir() {
		uid, ok := fileUID(fi)
		if !ok || uid != rootUID || fi.Mode().Perm()&0o022 != 0 {
			if err := chownRoot(Dir); err != nil {
				return err
			}
			if err := os.Chmod(Dir, 0o755); err != nil {
				return err
			}
		}
	}
	return checkDir()
}

func marshal(v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func writeAtomic(name string, v any) error {
	if err := ensureDir(); err != nil {
		return err
	}
	b, err := marshal(v)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(Dir, "."+name+".*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(Dir, name)); err != nil {
		return err
	}
	return syncDir()
}

func syncDir() error {
	d, err := os.Open(Dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func Write(p *ConfigUser) error {
	if err := writeAtomic(FileName, p); err != nil {
		return err
	}
	removeCapturedOwner()
	return nil
}

func removeCapturedOwner() {
	if err := os.Remove(filepath.Join(Dir, CapturedOwnerName)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("W! Unable to remove %s: %v", filepath.Join(Dir, CapturedOwnerName), err)
	}
}

func Create(p *ConfigUser) error {
	if err := ensureDir(); err != nil {
		return err
	}
	b, err := marshal(p)
	if err != nil {
		return err
	}
	path := filepath.Join(Dir, FileName)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|oNoFollow, 0o644)
	if err != nil {
		return err
	}
	afterCreateOpen(f)
	fail := func(err error) error {
		f.Close()
		os.Remove(path)
		return err
	}
	if _, err := f.Write(b); err != nil {
		return fail(err)
	}
	if err := f.Chmod(0o644); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return fail(err)
	}
	removeCapturedOwner()
	return nil
}

var afterCreateOpen = func(*os.File) {}

func Stage(op Op) error {
	op.Version = formatVersion
	return writeAtomic(StagedName, op)
}

func ReadStaged() (*Op, error) {
	op := &Op{}
	if err := readJSONFile(StagedName, op); err != nil {
		return nil, err
	}
	if op.Version != formatVersion {
		return nil, fmt.Errorf("staged run user change has unsupported version")
	}
	return op, nil
}

func ClearStaged() error {
	err := os.Remove(filepath.Join(Dir, StagedName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func Load() (*ConfigUser, bool, error) {
	p, err := Read()
	if err == nil {
		return p, false, nil
	}
	if !errors.Is(err, ErrNotExist) {
		return nil, false, err
	}
	p, err = Seed()
	if err != nil {
		return nil, false, fmt.Errorf("unable to record run user from current config: %w", err)
	}
	return p, true, nil
}

func SetPathsForTest(dir, etcDir string, uid int) func() {
	oldDir, oldEtc, oldUID := Dir, EtcDir, rootUID
	Dir, EtcDir, rootUID = dir, etcDir, uid
	return func() { Dir, EtcDir, rootUID = oldDir, oldEtc, oldUID }
}
