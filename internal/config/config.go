package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
)

// splitCSV splits a comma-separated env value, trimming whitespace and dropping empties.
func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

type Config struct {
	ListenAddr string `toml:"listen_addr"`
	DataDir    string `toml:"data_dir"`
	Debug      bool   `toml:"debug"`

	// 32-byte hex-encoded key for session encryption
	SessionKey    [32]byte `toml:"-"`
	SessionKeyHex string   `toml:"session_key"`

	// Session timeouts
	SessionIdleTimeout     int `toml:"session_idle_timeout_days"`
	SessionAbsoluteTimeout int `toml:"session_absolute_timeout_days"`

	// Mail Host integration (optional)
	MailHost MailHostConfig `toml:"mailhost"`

	// Rate limiting
	LoginRateLimit int `toml:"login_rate_limit_per_min"`
}

type MailHostConfig struct {
	Enabled      bool   `toml:"enabled"`
	APIAddr      string `toml:"api_addr"`
	AdminKey     string `toml:"admin_key"`
	WebmailURL   string `toml:"webmail_url"`
	ProviderName string `toml:"provider_name"`

	// Admin console (optional). Mailboxes listed here get the in-webmail admin
	// console. Empty (default) means no admin console anywhere.
	AdminEmails []string `toml:"admin_emails"`

	// ShowSecurity controls whether the per-account Security panel (Heimdal +
	// whitelists) is shown. Defaults to false on standalone installs.
	ShowSecurity bool `toml:"show_security"`

	// Mail Host domain discovery (optional, standalone). Domains served by this
	// host and the IMAP/SMTP host clients should use for login auto-discovery.
	Domains  []string `toml:"domains"`
	IMAPHost string   `toml:"imap_host"`
	SMTPHost string   `toml:"smtp_host"`
}

func Load(path string) (*Config, error) {
	cfg := &Config{
		ListenAddr:             "127.0.0.1:8092",
		DataDir:                "/var/lib/bifrost-webmail",
		SessionIdleTimeout:     7,
		SessionAbsoluteTimeout: 30,
		LoginRateLimit:         10,
	}
	cfg.MailHost.APIAddr = "http://127.0.0.1:8091"
	cfg.MailHost.ShowSecurity = false

	if _, err := os.Stat(path); err == nil {
		if _, err := toml.DecodeFile(path, cfg); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", path, err)
		}
	}

	// Override from env
	if v := os.Getenv("LISTEN_ADDR"); v != "" {
		cfg.ListenAddr = v
	}
	if v := os.Getenv("DATA_DIR"); v != "" {
		cfg.DataDir = v
	}
	if v := os.Getenv("SESSION_KEY"); v != "" {
		cfg.SessionKeyHex = v
	}
	if v := os.Getenv("MAILHOST_ADMIN_KEY"); v != "" {
		cfg.MailHost.AdminKey = v
		cfg.MailHost.Enabled = true
	}
	if v := os.Getenv("WEBMAIL_BASE_URL"); v != "" {
		cfg.MailHost.WebmailURL = v
	}
	if v := os.Getenv("MAILHOST_PROVIDER_NAME"); v != "" {
		cfg.MailHost.ProviderName = v
	}
	if v := os.Getenv("MAILHOST_ADMIN_EMAILS"); v != "" {
		cfg.MailHost.AdminEmails = splitCSV(v)
	}
	if v := os.Getenv("MAILHOST_DOMAINS"); v != "" {
		cfg.MailHost.Domains = splitCSV(v)
	}
	if v := os.Getenv("MAILHOST_IMAP_HOST"); v != "" {
		cfg.MailHost.IMAPHost = v
	}
	if v := os.Getenv("MAILHOST_SMTP_HOST"); v != "" {
		cfg.MailHost.SMTPHost = v
	}

	if err := cfg.parseSessionKey(); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(cfg.DataDir, 0750); err != nil {
		return nil, fmt.Errorf("creating data dir: %w", err)
	}

	return cfg, nil
}

func (c *Config) parseSessionKey() error {
	if c.SessionKeyHex == "" {
		// Generate an ephemeral key (sessions won't survive restarts without a configured key)
		if _, err := rand.Read(c.SessionKey[:]); err != nil {
			return fmt.Errorf("generating session key: %w", err)
		}
		return nil
	}

	b, err := hex.DecodeString(c.SessionKeyHex)
	if err != nil || len(b) != 32 {
		return fmt.Errorf("session_key must be 64 hex chars (32 bytes)")
	}
	copy(c.SessionKey[:], b)
	return nil
}
