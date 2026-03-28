package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/fsnotify/fsnotify"
	"github.com/pelletier/go-toml/v2"
	"github.com/spf13/viper"
)

type Config struct {
	Accounts []AccountConfig `toml:"accounts" mapstructure:"accounts" json:"accounts"`
}

type AccountConfig struct {
	Name          string     `toml:"name"           mapstructure:"name"           json:"name"`
	IMAP          IMAPConfig `toml:"imap"           mapstructure:"imap"           json:"imap"`
	SMTP          SMTPConfig `toml:"smtp"           mapstructure:"smtp"           json:"smtp"`
	ArchiveFolder string     `toml:"archive_folder" mapstructure:"archive_folder" json:"archive_folder"`
	DraftsFolder  string     `toml:"drafts_folder"  mapstructure:"drafts_folder"  json:"drafts_folder"`
}

type IMAPConfig struct {
	Host     string `toml:"host"     mapstructure:"host"     json:"host"`
	Port     int    `toml:"port"     mapstructure:"port"     json:"port"`
	Username string `toml:"username" mapstructure:"username" json:"username"`
	Password string `toml:"password" mapstructure:"password" json:"password"`
	TLS      bool   `toml:"tls"      mapstructure:"tls"      json:"tls"`
}

type SMTPConfig struct {
	Host     string `toml:"host"     mapstructure:"host"     json:"host"`
	Port     int    `toml:"port"     mapstructure:"port"     json:"port"`
	Username string `toml:"username" mapstructure:"username" json:"username"`
	Password string `toml:"password" mapstructure:"password" json:"password"`
	TLS      bool   `toml:"tls"      mapstructure:"tls"      json:"tls"`
	StartTLS bool   `toml:"starttls" mapstructure:"starttls" json:"starttls"`
}

// ConfigPath returns the default path to the TOML config file (~/.config/mcp-imap/config.toml).
func ConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("could not determine home directory: %w", err)
	}
	return filepath.Join(home, ".config", "mcp-imap", "config.toml"), nil
}

// Load reads the config from disk using Viper. Returns an empty config if the file does not exist.
func Load(overridePath string) (*Config, error) {
	path, err := resolvePath(overridePath)
	if err != nil {
		return nil, err
	}

	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("toml")

	if err := v.ReadInConfig(); err != nil {
		if os.IsNotExist(err) {
			return &Config{}, nil
		}
		// Viper wraps the underlying error; check by type too.
		if _, ok := err.(viper.ConfigFileNotFoundError); ok {
			return &Config{}, nil
		}
		return nil, fmt.Errorf("reading config: %w", err)
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}

	applyDefaults(&cfg)
	return &cfg, nil
}

// Save writes the config to disk as TOML, creating directories as needed.
func Save(cfg *Config, overridePath string) error {
	path, err := resolvePath(overridePath)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("creating config directory: %w", err)
	}

	data, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshaling config: %w", err)
	}

	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("writing config: %w", err)
	}

	return nil
}

// Watch monitors the config file for changes and calls onChange on every
// successful reload. It returns immediately; watching runs in the background.
func Watch(overridePath string, onChange func(*Config, error)) error {
	path, err := resolvePath(overridePath)
	if err != nil {
		return err
	}

	// Ensure the directory exists so fsnotify can watch it.
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("creating config directory: %w", err)
	}

	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("toml")
	_ = v.ReadInConfig() // silent initial read; file may not exist yet

	v.OnConfigChange(func(_ fsnotify.Event) {
		if err := v.ReadInConfig(); err != nil {
			onChange(nil, fmt.Errorf("reloading config: %w", err))
			return
		}
		var cfg Config
		if err := v.Unmarshal(&cfg); err != nil {
			onChange(nil, fmt.Errorf("parsing reloaded config: %w", err))
			return
		}
		applyDefaults(&cfg)
		onChange(&cfg, nil)
	})
	v.WatchConfig()

	return nil
}

// GetAccount returns the named account, or the first account if name is empty.
func (c *Config) GetAccount(name string) (*AccountConfig, error) {
	if len(c.Accounts) == 0 {
		return nil, fmt.Errorf("no accounts configured")
	}
	if name == "" {
		return &c.Accounts[0], nil
	}
	for i := range c.Accounts {
		if c.Accounts[i].Name == name {
			return &c.Accounts[i], nil
		}
	}
	return nil, fmt.Errorf("account %q not found", name)
}

func resolvePath(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	return ConfigPath()
}

func applyDefaults(cfg *Config) {
	for i := range cfg.Accounts {
		acc := &cfg.Accounts[i]
		if acc.IMAP.Port == 0 {
			acc.IMAP.Port = 993
		}
		if acc.SMTP.Port == 0 {
			acc.SMTP.Port = 587
		}
		if acc.ArchiveFolder == "" {
			acc.ArchiveFolder = "Archive"
		}
		if acc.DraftsFolder == "" {
			acc.DraftsFolder = "Drafts"
		}
	}
}
