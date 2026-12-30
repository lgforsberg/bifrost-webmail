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

	// The mail server people sign in to.
	Mail MailConfig `toml:"mail"`

	// Legacy holds the [mailhost] keys of earlier versions that are still
	// honoured (see applyLegacy), so an existing config keeps working.
	Legacy legacyMailHost `toml:"mailhost"`

	// Rate limiting
	LoginRateLimit int `toml:"login_rate_limit_per_min"`

	// TrustedProxies are the networks (CIDR or single address) whose
	// X-Real-IP, X-Forwarded-For and X-Forwarded-Proto headers are
	// believed. This machine is always trusted.
	TrustedProxies []string `toml:"trusted_proxies"`
}

// MailConfig names the one mail server this installation serves. By default
// it is the only server anyone can sign in to: the login form asks for an
// address and a password and nothing else. AllowOtherServers brings back
// provider detection and the "Server settings" fields, for a personal
// installation that reads mail from several providers.
type MailConfig struct {
	IMAPHost string `toml:"imap_host"`
	IMAPPort int    `toml:"imap_port"`
	// "tls" (default), "starttls", or "none" for a server on the same machine.
	IMAPEncryption string `toml:"imap_encryption"`
	SMTPHost       string `toml:"smtp_host"`
	SMTPPort       int    `toml:"smtp_port"`
	SMTPEncryption string `toml:"smtp_encryption"`

	AllowOtherServers bool `toml:"allow_other_servers"`
	// Domains whose addresses always use the server above, whatever is
	// typed into the form. Only consulted when AllowOtherServers is set.
	Domains []string `toml:"domains"`
}

// legacyMailHost is what remains of the [mailhost] section. The Mail Host
// management module is gone; its server and domain settings live on as
// defaults for [mail].
type legacyMailHost struct {
	Enabled  bool     `toml:"enabled"`
	AdminKey string   `toml:"admin_key"`
	Domains  []string `toml:"domains"`
	IMAPHost string   `toml:"imap_host"`
	SMTPHost string   `toml:"smtp_host"`
}

// ModuleConfigured reports whether the config still asks for the removed
// Mail Host module, so startup can say that it no longer exists.
func (c *Config) ModuleConfigured() bool {
	return c.Legacy.Enabled || c.Legacy.AdminKey != ""
}

func Load(path string) (*Config, error) {
	cfg := &Config{
		ListenAddr:             "127.0.0.1:8092",
		DataDir:                "/var/lib/bifrost-webmail",
		SessionIdleTimeout:     7,
		SessionAbsoluteTimeout: 30,
		LoginRateLimit:         10,
	}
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
		cfg.Legacy.AdminKey = v
	}
	if v := os.Getenv("MAILHOST_DOMAINS"); v != "" {
		cfg.Legacy.Domains = splitCSV(v)
	}
	if v := os.Getenv("MAILHOST_IMAP_HOST"); v != "" {
		cfg.Legacy.IMAPHost = v
	}
	if v := os.Getenv("MAILHOST_SMTP_HOST"); v != "" {
		cfg.Legacy.SMTPHost = v
	}
	if v := os.Getenv("MAIL_IMAP_HOST"); v != "" {
		cfg.Mail.IMAPHost = v
	}
	if v := os.Getenv("MAIL_SMTP_HOST"); v != "" {
		cfg.Mail.SMTPHost = v
	}
	if v := os.Getenv("MAIL_DOMAINS"); v != "" {
		cfg.Mail.Domains = splitCSV(v)
	}
	cfg.applyLegacy()

	if err := cfg.parseSessionKey(); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(cfg.DataDir, 0750); err != nil {
		return nil, fmt.Errorf("creating data dir: %w", err)
	}

	return cfg, nil
}

// applyLegacy fills [mail] from the old [mailhost] keys where [mail] says
// nothing, and settles the defaults.
func (c *Config) applyLegacy() {
	m := &c.Mail
	if m.IMAPHost == "" {
		m.IMAPHost = strings.TrimSpace(c.Legacy.IMAPHost)
	}
	if m.SMTPHost == "" {
		m.SMTPHost = strings.TrimSpace(c.Legacy.SMTPHost)
	}
	if len(m.Domains) == 0 {
		m.Domains = c.Legacy.Domains
	}
	m.IMAPHost, m.SMTPHost = strings.TrimSpace(m.IMAPHost), strings.TrimSpace(m.SMTPHost)
	if m.IMAPHost == "" {
		m.IMAPHost = m.SMTPHost
	}
	if m.SMTPHost == "" {
		m.SMTPHost = m.IMAPHost
	}
	if m.IMAPEncryption == "" {
		m.IMAPEncryption = "tls"
		if m.IMAPPort == 143 {
			m.IMAPEncryption = "starttls"
		}
	}
	if m.IMAPPort == 0 {
		m.IMAPPort = 993
		if m.IMAPEncryption == "starttls" {
			m.IMAPPort = 143
		}
	}
	if m.SMTPEncryption == "" {
		m.SMTPEncryption = "starttls"
		if m.SMTPPort == 465 {
			m.SMTPEncryption = "tls"
		}
	}
	if m.SMTPPort == 0 {
		m.SMTPPort = 587
		if m.SMTPEncryption == "tls" {
			m.SMTPPort = 465
		}
	}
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
