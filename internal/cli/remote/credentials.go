// Copyright 2026 The Tanpopo Authors.
// Licensed under the Apache License, Version 2.0.

package remote

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/nguywnben/tanpopo/internal/extension/testharness"
	"github.com/nguywnben/tanpopo/internal/pkg/i18n"
)

// TP-IMP-0093 (FEAT-123/BR-123-03, AC-123-03): multi-context credential
// custody. Primary store is the 0600 config file
// ($XDG_CONFIG_HOME/tanpopo/config.yaml) behind a Store seam so an OS
// keyring backend can replace it without caller changes. Reading refuses
// group/world-readable files on POSIX (exit 14) instead of trusting them.

type credentialProfile struct {
	AdminURL string `yaml:"admin_url,omitempty"`
	Org      string `yaml:"org,omitempty"`
	Project  string `yaml:"project,omitempty"`
	Env      string `yaml:"env,omitempty"`
	Token    string `yaml:"token,omitempty"`
}

type credentialFile struct {
	CurrentProfile string                       `yaml:"current_profile,omitempty"`
	Profiles       map[string]credentialProfile `yaml:"profiles"`
}

// credentialStore persists named CLI profiles.
type credentialStore interface {
	Load(profile string) (credentialProfile, bool, error)
	Save(profile string, value credentialProfile) error
	Delete(profile string) (bool, error)
}

type fileCredentialStore struct {
	path string
}

func flagString(ptr *string) string {
	if ptr == nil {
		return ""
	}
	return strings.TrimSpace(*ptr)
}

func rawEnv(opts Options, name string) string {
	lookup := opts.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}
	value, _ := lookup(name)
	return strings.TrimSpace(value)
}

func credentialConfigPath(opts Options) string {
	if strings.TrimSpace(opts.ConfigDir) != "" {
		return filepath.Join(opts.ConfigDir, "config.yaml")
	}
	if dir := rawEnv(opts, "TANPOPO_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "config.yaml")
	}
	if xdg := rawEnv(opts, "XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "tanpopo", "config.yaml")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "tanpopo", "config.yaml")
}

func newFileCredentialStore(opts Options) *fileCredentialStore {
	return &fileCredentialStore{path: credentialConfigPath(opts)}
}

// gateCredentialFile refuses non-regular, symlinked, or
// group/world-readable credential files. It runs before any read or
// parse so no caller ever trusts content from an insecure file.
func gateCredentialFile(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errInsecureCredential
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return errInsecureCredential
	}
	return nil
}

func (s *fileCredentialStore) loadRaw() (credentialFile, bool, error) {
	var out credentialFile
	out.Profiles = map[string]credentialProfile{}
	if s.path == "" {
		return out, false, nil
	}
	if err := gateCredentialFile(s.path); err != nil {
		return out, false, err
	}
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return out, false, nil
	}
	if err != nil {
		return out, false, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return out, true, nil
	}
	if err := yaml.Unmarshal(raw, &out); err != nil {
		return out, true, err
	}
	if out.Profiles == nil {
		out.Profiles = map[string]credentialProfile{}
	}
	return out, true, nil
}

func selectedProfileName(opts Options, file credentialFile) string {
	if value := flagString(opts.ProfileFlag); value != "" {
		return value
	}
	if strings.TrimSpace(opts.Profile) != "" {
		return strings.TrimSpace(opts.Profile)
	}
	if value := rawEnv(opts, "TANPOPO_PROFILE"); value != "" {
		return value
	}
	if strings.TrimSpace(file.CurrentProfile) != "" {
		return strings.TrimSpace(file.CurrentProfile)
	}
	return "default"
}

func insecureCredentialError(loc i18n.Locale) error {
	return cliError(testharness.ExitSecurity, i18n.T(loc, "cli.remote.login.err.insecure_file"), nil)
}

// Load returns the named profile, refusing insecure files before parsing.
// Callers map errInsecureCredential to the localized exit-14 error.
func (s *fileCredentialStore) Load(profile string) (credentialProfile, bool, error) {
	if s.path == "" {
		return credentialProfile{}, false, nil
	}
	file, _, err := s.loadRaw()
	if err != nil {
		return credentialProfile{}, false, err
	}
	value, ok := file.Profiles[profile]
	return value, ok, nil
}

// Save writes the full profile set atomically with 0600 permissions,
// repairing file posture on login rather than reading an insecure file.
func (s *fileCredentialStore) Save(profile string, value credentialProfile) error {
	if s.path == "" {
		return errors.New("credential config path unavailable")
	}
	file, _, err := s.loadRaw()
	if errors.Is(err, errInsecureCredential) {
		// Never carry unchecked profiles from an insecure file into the
		// next 0600 write; start from a fresh profile set.
		file = credentialFile{Profiles: map[string]credentialProfile{}}
	} else if err != nil {
		return err
	}
	file.Profiles[profile] = value
	file.CurrentProfile = profile
	return s.write(file)
}

func (s *fileCredentialStore) Delete(profile string) (bool, error) {
	if s.path == "" {
		return false, nil
	}
	file, exists, err := s.loadRaw()
	if err != nil {
		return false, err
	}
	if !exists {
		return false, nil
	}
	if _, ok := file.Profiles[profile]; !ok {
		return false, nil
	}
	delete(file.Profiles, profile)
	if file.CurrentProfile == profile {
		file.CurrentProfile = ""
	}
	if len(file.Profiles) == 0 {
		if err := os.Remove(s.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		return true, nil
	}
	return true, s.write(file)
}

func (s *fileCredentialStore) write(file credentialFile) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := yaml.Marshal(file)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.yaml")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, s.path)
}

var errInsecureCredential = errors.New("insecure credential file")

type remoteTarget struct {
	Base    string
	Token   string
	Org     string
	Project string
	Env     string
	Profile string
}

// resolveRemoteTarget applies documented precedence:
// explicit env > selected credential profile > compiled defaults.
// The profile file is read (and permission-checked) only when selection
// is explicit or env credentials are incomplete; a 0644 file then fails
// closed with exit 14 (AC-123-03) instead of being trusted.
func resolveRemoteTarget(opts Options) (remoteTarget, error) {
	loc := resolveLocale(opts)
	target := remoteTarget{
		Base:  rawEnv(opts, "TANPOPO_URL"),
		Token: rawEnv(opts, "TANPOPO_ADMIN_TOKEN"),
		Org:   rawEnv(opts, "TANPOPO_ORG"),
	}
	if value := flagString(opts.AdminURLFlag); value != "" {
		target.Base = value
	}
	if value := flagString(opts.OrgIDFlag); value != "" {
		target.Org = value
	}
	target.Project = rawEnv(opts, "TANPOPO_PROJECT")
	if value := flagString(opts.ProjectFlag); value != "" {
		target.Project = value
	}
	target.Env = rawEnv(opts, "TANPOPO_ENV")
	if value := flagString(opts.EnvFlag); value != "" {
		target.Env = value
	}
	explicit := flagString(opts.ProfileFlag) != "" || strings.TrimSpace(opts.Profile) != "" || rawEnv(opts, "TANPOPO_PROFILE") != ""
	needFile := explicit || target.Token == "" || target.Base == ""
	if needFile {
		store := newFileCredentialStore(opts)
		// loadRaw permission-gates before parsing, so the selected
		// profile name is never trusted from an insecure file.
		file, _, err := store.loadRaw()
		if errors.Is(err, errInsecureCredential) {
			return target, insecureCredentialError(loc)
		}
		if err != nil {
			return target, cliError(testharness.ExitContract, i18n.T(loc, "cli.remote.login.err.config_corrupt"), err)
		}
		name := selectedProfileName(opts, file)
		target.Profile = name
		profile, ok, err := store.Load(name)
		if errors.Is(err, errInsecureCredential) {
			return target, insecureCredentialError(loc)
		}
		if err != nil {
			return target, cliError(testharness.ExitContract, i18n.T(loc, "cli.remote.login.err.config_corrupt"), err)
		}
		if ok {
			if target.Base == "" {
				target.Base = strings.TrimSpace(profile.AdminURL)
			}
			if target.Token == "" {
				target.Token = strings.TrimSpace(profile.Token)
			}
			if target.Org == "" {
				target.Org = strings.TrimSpace(profile.Org)
			}
			if target.Project == "" {
				target.Project = strings.TrimSpace(profile.Project)
			}
			if target.Env == "" {
				target.Env = strings.TrimSpace(profile.Env)
			}
		}
	} else {
		target.Profile = selectedProfileName(opts, credentialFile{})
	}
	if target.Base == "" {
		target.Base = "http://127.0.0.1:8080"
	}
	return target, nil
}

func saveLoginProfile(opts Options, profile string, value credentialProfile) error {
	loc := resolveLocale(opts)
	if strings.TrimSpace(profile) == "" {
		profile = "default"
	}
	store := newFileCredentialStore(opts)
	if store.path == "" {
		return cliError(testharness.ExitInternal, i18n.T(loc, "cli.remote.login.err.config_path"), nil)
	}
	if err := store.Save(profile, value); err != nil {
		return cliError(testharness.ExitInternal, i18n.T(loc, "cli.remote.login.err.write_failed"), err)
	}
	return nil
}
