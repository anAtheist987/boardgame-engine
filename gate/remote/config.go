package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// Config holds explicit connection and layout settings for a remote host.
// It contains no project-specific host or path defaults.
type Config struct {
	Host          string            `json:"host"`
	RepoPath      string            `json:"repoPath"`
	WorkRoot      string            `json:"workRoot"`
	RunsRoot      string            `json:"runsRoot"`
	InputsRoot    string            `json:"inputsRoot"`
	GitRemote     string            `json:"gitRemote"`
	QueueCommand  string            `json:"queueCommand,omitempty"` // Absolute remote executable, no arguments.
	Timeout       int               `json:"timeout,omitempty"`      // Queue seconds, including wait.
	Env           map[string]string `json:"env,omitempty"`
	PathPrefix    []string          `json:"pathPrefix,omitempty"`
	InputPatterns []string          `json:"inputPatterns,omitempty"`
	DenyPatterns  []string          `json:"denyPatterns,omitempty"`
	CleanExclude  []string          `json:"cleanExclude,omitempty"`
	Width         int               `json:"width,omitempty"`
	SSHBinary     string            `json:"sshBinary,omitempty"`
	GitBinary     string            `json:"gitBinary,omitempty"`
	SSHArgs       []string          `json:"sshArgs,omitempty"`
}

// Overrides carries values parsed from CLI flags. Pointer fields and set flags
// distinguish an explicit empty value from an unset flag.
type Overrides struct {
	ConfigFile    string
	Host          *string
	RepoPath      *string
	WorkRoot      *string
	RunsRoot      *string
	InputsRoot    *string
	GitRemote     *string
	QueueCommand  *string
	Timeout       *int
	Env           map[string]string
	PathPrefix    []string
	InputPatterns []string
	DenyPatterns  []string
	CleanExclude  []string
	Width         *int
	SSHBinary     *string
	GitBinary     *string
	SSHArgs       []string
}

// LoadConfig loads configuration with precedence: flags (ov) > environment
// (BGE_REMOTE_*) > JSON config file.
func LoadConfig(ov Overrides, lookupEnv func(string) (string, bool)) (Config, error) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	var cfg Config

	configFile := ov.ConfigFile
	if configFile == "" {
		if v, ok := lookupEnv("BGE_REMOTE_CONFIG"); ok && v != "" {
			configFile = v
		}
	}
	if configFile != "" {
		info, err := os.Lstat(configFile)
		if err != nil {
			return Config{}, err
		}
		if !info.Mode().IsRegular() || runtime.GOOS != "windows" && info.Mode().Perm()&0002 != 0 {
			return Config{}, errors.New("config must be a regular, non-symlink file without world write access")
		}
		f, err := os.Open(configFile)
		if err != nil {
			return Config{}, err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !os.SameFile(info, st) || st.Mode() != info.Mode() {
			return Config{}, errors.New("config changed while opening")
		}
		data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
		if err != nil {
			return Config{}, fmt.Errorf("read config %q: %w", configFile, err)
		}
		if len(data) > 1<<20 || !json.Valid(data) {
			return Config{}, errors.New("invalid or oversized remote config")
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		// An absent queueCommand selects direct mode. Reject an explicit
		// null or empty setting rather than silently dropping admission.
		file := struct {
			*Config
			Queue json.RawMessage `json:"queueCommand"`
		}{Config: &cfg}
		if err := dec.Decode(&file); err != nil {
			return Config{}, fmt.Errorf("parse config %q: %w", configFile, err)
		}
		if file.Queue != nil && (json.Unmarshal(file.Queue, &cfg.QueueCommand) != nil || cfg.QueueCommand == "") {
			return Config{}, errors.New("queueCommand must name an executable")
		}
	}
	if cfg.Env == nil {
		cfg.Env = make(map[string]string)
	}

	if err := applyEnvOverrides(&cfg, lookupEnv); err != nil {
		return Config{}, err
	}
	if ov.QueueCommand != nil && *ov.QueueCommand == "" {
		return Config{}, errors.New("queue-command must name an executable")
	}
	if ov.Timeout != nil && *ov.Timeout <= 0 {
		return Config{}, errors.New("timeout must be positive seconds")
	}
	applyFlagOverrides(&cfg, ov)
	return cfg, nil
}

func applyEnvOverrides(cfg *Config, lookup func(string) (string, bool)) error {
	setStr := func(name string, dst *string) {
		if v, ok := lookup(name); ok && v != "" {
			*dst = v
		}
	}
	setStr("BGE_REMOTE_HOST", &cfg.Host)
	setStr("BGE_REMOTE_REPO_PATH", &cfg.RepoPath)
	setStr("BGE_REMOTE_WORK_ROOT", &cfg.WorkRoot)
	setStr("BGE_REMOTE_RUNS_ROOT", &cfg.RunsRoot)
	setStr("BGE_REMOTE_INPUTS_ROOT", &cfg.InputsRoot)
	setStr("BGE_REMOTE_GIT_REMOTE", &cfg.GitRemote)
	setStr("BGE_REMOTE_QUEUE_COMMAND", &cfg.QueueCommand)
	if v, ok := lookup("BGE_REMOTE_TIMEOUT"); ok && v != "" {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n <= 0 {
			return errors.New("BGE_REMOTE_TIMEOUT must be positive seconds")
		}
		cfg.Timeout = n
	}
	setStr("BGE_REMOTE_SSH_BINARY", &cfg.SSHBinary)
	setStr("BGE_REMOTE_GIT_BINARY", &cfg.GitBinary)

	if v, ok := lookup("BGE_REMOTE_PATH_PREFIX"); ok && v != "" {
		list, err := parseListEnv("BGE_REMOTE_PATH_PREFIX", v)
		if err != nil {
			return err
		}
		cfg.PathPrefix = list
	}
	if v, ok := lookup("BGE_REMOTE_INPUT_PATTERNS"); ok && v != "" {
		list, err := parseListEnv("BGE_REMOTE_INPUT_PATTERNS", v)
		if err != nil {
			return err
		}
		cfg.InputPatterns = list
	}
	if v, ok := lookup("BGE_REMOTE_DENY_PATTERNS"); ok && v != "" {
		list, err := parseListEnv("BGE_REMOTE_DENY_PATTERNS", v)
		if err != nil {
			return err
		}
		cfg.DenyPatterns = list
	}
	if v, ok := lookup("BGE_REMOTE_CLEAN_EXCLUDE"); ok && v != "" {
		list, err := parseListEnv("BGE_REMOTE_CLEAN_EXCLUDE", v)
		if err != nil {
			return err
		}
		cfg.CleanExclude = list
	}
	if v, ok := lookup("BGE_REMOTE_SSH_ARGS"); ok && v != "" {
		list, err := parseListEnv("BGE_REMOTE_SSH_ARGS", v)
		if err != nil {
			return err
		}
		cfg.SSHArgs = list
	}
	if v, ok := lookup("BGE_REMOTE_WIDTH"); ok && v != "" {
		w, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || w < 0 {
			return fmt.Errorf("BGE_REMOTE_WIDTH must be a non-negative integer, got %q", v)
		}
		cfg.Width = w
	}
	if v, ok := lookup("BGE_REMOTE_ENV"); ok && v != "" {
		if strings.HasPrefix(strings.TrimSpace(v), "{") {
			var parsed map[string]string
			if err := json.Unmarshal([]byte(v), &parsed); err != nil {
				return fmt.Errorf("parse BGE_REMOTE_ENV JSON: %w", err)
			}
			for k, val := range parsed {
				cfg.Env[k] = val
			}
		} else {
			for _, item := range strings.Split(v, ";") {
				item = strings.TrimSpace(item)
				if item == "" {
					continue
				}
				k, val, ok := strings.Cut(item, "=")
				if !ok {
					return fmt.Errorf("BGE_REMOTE_ENV entry %q must be KEY=VALUE", item)
				}
				cfg.Env[strings.TrimSpace(k)] = val
			}
		}
	}
	return nil
}

func parseListEnv(name, raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "[") {
		var out []string
		if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
			return nil, fmt.Errorf("parse %s JSON: %w", name, err)
		}
		return out, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out, nil
}

func applyFlagOverrides(cfg *Config, ov Overrides) {
	if ov.Host != nil {
		cfg.Host = *ov.Host
	}
	if ov.RepoPath != nil {
		cfg.RepoPath = *ov.RepoPath
	}
	if ov.WorkRoot != nil {
		cfg.WorkRoot = *ov.WorkRoot
	}
	if ov.RunsRoot != nil {
		cfg.RunsRoot = *ov.RunsRoot
	}
	if ov.InputsRoot != nil {
		cfg.InputsRoot = *ov.InputsRoot
	}
	if ov.GitRemote != nil {
		cfg.GitRemote = *ov.GitRemote
	}
	if ov.QueueCommand != nil {
		cfg.QueueCommand = *ov.QueueCommand
	}
	if ov.Timeout != nil {
		cfg.Timeout = *ov.Timeout
	}
	if ov.SSHBinary != nil {
		cfg.SSHBinary = *ov.SSHBinary
	}
	if ov.GitBinary != nil {
		cfg.GitBinary = *ov.GitBinary
	}
	if ov.Width != nil {
		cfg.Width = *ov.Width
	}
	if len(ov.PathPrefix) > 0 {
		cfg.PathPrefix = append([]string(nil), ov.PathPrefix...)
	}
	if len(ov.InputPatterns) > 0 {
		cfg.InputPatterns = append([]string(nil), ov.InputPatterns...)
	}
	if len(ov.DenyPatterns) > 0 {
		cfg.DenyPatterns = append([]string(nil), ov.DenyPatterns...)
	}
	if len(ov.CleanExclude) > 0 {
		cfg.CleanExclude = append([]string(nil), ov.CleanExclude...)
	}
	if len(ov.SSHArgs) > 0 {
		cfg.SSHArgs = append([]string(nil), ov.SSHArgs...)
	}
	for k, v := range ov.Env {
		cfg.Env[k] = v
	}
}

func (c Config) sshBin() string {
	if c.SSHBinary != "" {
		return c.SSHBinary
	}
	return "ssh"
}

func (c Config) gitBin() string {
	if c.GitBinary != "" {
		return c.GitBinary
	}
	return "git"
}

// Validate checks host, environment, and path fields required by subcommand.
func (c Config) Validate(subcmd string) error {
	if err := ValidateHost(c.Host); err != nil {
		return err
	}
	if c.Width < 0 {
		return fmt.Errorf("width must be non-negative, got %d", c.Width)
	}
	if c.QueueCommand != "" {
		if _, err := ValidateRoot("queueCommand", c.QueueCommand); err != nil {
			return err
		}
		if c.Timeout < 0 || c.Timeout > 604800 {
			return errors.New("queue timeout must be 1..604800 seconds or omitted")
		}
		if (subcmd == "sh" || subcmd == "gate" || subcmd == "start") && (c.Width < 1 || c.Width > 48) {
			return errors.New("set width to request 1..48 queue cores")
		}
	} else if c.Timeout != 0 {
		return errors.New("timeout requires queueCommand")
	}
	for _, p := range c.PathPrefix {
		if err := rejectControlLines(p); err != nil {
			return fmt.Errorf("pathPrefix: %w", err)
		}
		if p == "" || !strings.HasPrefix(p, "/") {
			return fmt.Errorf("pathPrefix entry %q must be an absolute POSIX path", p)
		}
	}
	for k, v := range c.Env {
		if c.QueueCommand != "" {
			switch k {
			case "GOMAXPROCS", "BGE_OUT", "TMPDIR", "TMP", "TEMP", "GOTMPDIR":
				return fmt.Errorf("%s belongs to the queue, remove it from env", k)
			}
		}
		if err := ValidateEnvKey(k); err != nil {
			return err
		}
		if err := ValidateEnvValue(k, v); err != nil {
			return err
		}
	}
	for _, pat := range c.CleanExclude {
		if err := rejectControlLines(pat); err != nil {
			return fmt.Errorf("cleanExclude: %w", err)
		}
		if pat == "" {
			return errors.New("cleanExclude contains an empty pattern")
		}
	}
	switch subcmd {
	case "sh":
		// WorkRoot is optional for sh; if provided, validate it so cd target is safe.
		if c.WorkRoot != "" {
			if _, err := ValidateRoot("workRoot", c.WorkRoot); err != nil {
				return err
			}
		}
	case "gate", "start":
		if _, err := ValidateRoot("repoPath", c.RepoPath); err != nil {
			return err
		}
		if subcmd == "start" {
			if _, err := ValidateRoot("runsRoot", c.RunsRoot); err != nil {
				return err
			}
		} else if c.QueueCommand == "" {
			if _, err := ValidateRoot("workRoot", c.WorkRoot); err != nil {
				return err
			}
		}
		if c.QueueCommand == "" {
			if err := ValidateGitRemote(c.GitRemote); err != nil {
				return err
			}
		}
		if c.InputsRoot != "" {
			if _, err := ValidateRoot("inputsRoot", c.InputsRoot); err != nil {
				return err
			}
		}
	case "status", "fetch":
		if subcmd == "status" && c.QueueCommand != "" {
			return nil
		}
		if _, err := ValidateRoot("runsRoot", c.RunsRoot); err != nil {
			return err
		}
	case "inputs":
		if _, err := ValidateRoot("inputsRoot", c.InputsRoot); err != nil {
			return err
		}
		if len(c.InputPatterns) == 0 {
			return errors.New("inputPatterns must be non-empty for inputs")
		}
	default:
		return fmt.Errorf("unknown subcommand %q", subcmd)
	}
	return nil
}

// EffectiveEnv returns sorted exports. Only direct mode supplies GOMAXPROCS,
// and only when the caller has not set it explicitly.
func (c Config) EffectiveEnv() []struct{ K, V string } {
	m := make(map[string]string, len(c.Env)+1)
	for k, v := range c.Env {
		m[k] = v
	}
	if c.Width > 0 && c.QueueCommand == "" {
		if _, ok := m["GOMAXPROCS"]; !ok {
			m["GOMAXPROCS"] = strconv.Itoa(c.Width)
		}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]struct{ K, V string }, 0, len(keys))
	for _, k := range keys {
		out = append(out, struct{ K, V string }{K: k, V: m[k]})
	}
	return out
}
