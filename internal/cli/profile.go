package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// defaultAPIURL is the built-in control-plane address when no flag, env or
// profile supplies one.
const defaultAPIURL = "http://127.0.0.1:8080"

// profile is one named entry under profiles.<name> in the CLI config file.
// It deliberately has no token value: the token lives in a separate 0600 file
// referenced by token_file (CLI3). Token exists only to detect and reject an
// inline secret, never to use it.
type profile struct {
	APIURL    string `json:"api_url"`
	Env       string `json:"env"`
	Workspace string `json:"workspace"`
	TokenFile string `json:"token_file"`
	Token     string `json:"token"`
}

type profileFile struct {
	Profiles map[string]profile `json:"profiles"`
}

// resolvedProfile is the selected profile plus the file it came from. A zero
// resolvedProfile means "no profile applies"; built-in defaults remain.
type resolvedProfile struct {
	name string
	path string
	profile
}

// WithProfiles enables the profile surface (~/.config/acp-prod/config.json or
// --config / ACP_PROD_CONFIG). The acp binary enables it; library callers that
// pass explicit baseURL/token keep the legacy behavior.
func (c *Runner) WithProfiles() *Runner {
	c.profiles = true
	return c
}

// WithConfigPath pins the profile file path and enables profiles (tests).
func (c *Runner) WithConfigPath(path string) *Runner {
	c.configPath = path
	c.profiles = true
	return c
}

func (c *Runner) getenvValue(key string) string {
	if c.getenv == nil {
		return ""
	}
	return c.getenv(key)
}

// profileFilePath resolves the config file: --config flag > explicit
// WithConfigPath > ACP_PROD_CONFIG > ACP_PROD_CONFIG_DIR/config.json >
// ~/.config/acp-prod/config.json.
func (c *Runner) profileFilePath(flagPath string) string {
	if flagPath != "" {
		return flagPath
	}
	if c.configPath != "" {
		return c.configPath
	}
	if v := c.getenvValue("ACP_PROD_CONFIG"); v != "" {
		return v
	}
	if dir := c.getenvValue("ACP_PROD_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "config.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "acp-prod", "config.json")
}

// loadProfile selects --profile flag > ACP_PROD_PROFILE > "default" and reads
// that entry. A missing file is only tolerated for the implicit default, so an
// env-only setup keeps working; explicitly selecting a profile that does not
// exist is a stable usage error instead of silently running against another
// environment.
func (c *Runner) loadProfile(flagName, flagPath string) (resolvedProfile, error) {
	name, explicit := flagName, flagName != ""
	if name == "" {
		name = c.getenvValue("ACP_PROD_PROFILE")
		explicit = name != ""
	}
	if name == "" {
		name = "default"
	}
	path := c.profileFilePath(flagPath)
	if path == "" {
		if explicit {
			return resolvedProfile{}, errUsage("profile " + quote(name) + " not found: no config path (set ACP_PROD_CONFIG)")
		}
		return resolvedProfile{name: name}, nil
	}
	data, err := c.readFile(path)
	if err != nil {
		if os.IsNotExist(err) && !explicit {
			return resolvedProfile{name: name, path: path}, nil
		}
		return resolvedProfile{}, errUsage("profile " + quote(name) + " not found in " + path)
	}
	var f profileFile
	if err := json.Unmarshal(data, &f); err != nil {
		return resolvedProfile{}, errUsage("config " + path + ": " + err.Error())
	}
	p, ok := f.Profiles[name]
	if !ok {
		if !explicit && name == "default" {
			return resolvedProfile{name: name, path: path}, nil
		}
		return resolvedProfile{}, errUsage("profile " + quote(name) + " not found in " + path)
	}
	if p.Token != "" {
		return resolvedProfile{}, errUsage("config " + path + ": profile " + quote(name) + " stores a token value; use token_file with mode 0600")
	}
	p.TokenFile = resolveConfigRelative(path, p.TokenFile)
	p.APIURL = strings.TrimRight(p.APIURL, "/")
	return resolvedProfile{name: name, path: path, profile: p}, nil
}

func quote(s string) string { return fmt.Sprintf("%q", s) }

// resolveConfigRelative expands a leading ~/ and resolves a relative path
// against the directory holding the config file, so profiles do not depend on
// the caller's current working directory.
func resolveConfigRelative(configPath, p string) string {
	if p == "" {
		return ""
	}
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return p
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
		return p
	}
	if !filepath.IsAbs(p) {
		return filepath.Join(filepath.Dir(configPath), p)
	}
	return p
}
