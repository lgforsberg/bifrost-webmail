package config

import (
	"os"
	"path/filepath"
	"testing"
)

func load(t *testing.T, body string) *Config {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	body = "data_dir = \"" + filepath.Join(dir, "data") + "\"\n" + body
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// A config written for the removed Mail Host module keeps signing people in
// to the same server, without being edited.
func TestLegacyMailHostSection(t *testing.T) {
	cfg := load(t, `
[mailhost]
provider_name = "Example Mail"
enabled = false
show_security = false
webmail_url = "https://webmail.example.net"
domains = ["mail.example.net", "example.net"]
imap_host = "mail.example.net"
smtp_host = "smtp.example.net"
`)
	m := cfg.Mail
	if m.IMAPHost != "mail.example.net" || m.IMAPPort != 993 || m.IMAPEncryption != "tls" {
		t.Errorf("IMAP: %s:%d %s", m.IMAPHost, m.IMAPPort, m.IMAPEncryption)
	}
	if m.SMTPHost != "smtp.example.net" || m.SMTPPort != 587 || m.SMTPEncryption != "starttls" {
		t.Errorf("SMTP: %s:%d %s", m.SMTPHost, m.SMTPPort, m.SMTPEncryption)
	}
	if m.AllowOtherServers {
		t.Error("other servers allowed without being asked for")
	}
	if len(m.Domains) != 2 {
		t.Errorf("domains: %v", m.Domains)
	}
	if cfg.ModuleConfigured() {
		t.Error("a disabled module without a key counts as configured")
	}
}

func TestMailSection(t *testing.T) {
	cfg := load(t, `
trusted_proxies = ["10.0.0.0/8"]

[mail]
imap_host = "imap.example.net"
smtp_host = "smtp.example.net"
smtp_port = 465
allow_other_servers = true
domains = ["example.net"]

[mailhost]
enabled = true
admin_key = "k"
imap_host = "old.example.net"
`)
	m := cfg.Mail
	if m.IMAPHost != "imap.example.net" || m.IMAPPort != 993 || m.IMAPEncryption != "tls" {
		t.Errorf("IMAP: %s:%d %s", m.IMAPHost, m.IMAPPort, m.IMAPEncryption)
	}
	if m.SMTPHost != "smtp.example.net" || m.SMTPPort != 465 || m.SMTPEncryption != "tls" {
		t.Errorf("SMTP: %s:%d %s", m.SMTPHost, m.SMTPPort, m.SMTPEncryption)
	}
	if !m.AllowOtherServers || len(cfg.TrustedProxies) != 1 {
		t.Errorf("allow_other_servers %v, trusted_proxies %v", m.AllowOtherServers, cfg.TrustedProxies)
	}
	if !cfg.ModuleConfigured() {
		t.Error("an enabled module should be reported at startup")
	}
}

func TestDefaultsFollowPortAndEncryption(t *testing.T) {
	cases := []struct {
		toml                  string
		imapPort              int
		imapEnc               string
		smtpPort              int
		smtpEnc, wantSMTPHost string
	}{
		{`imap_host = "m.example.net"`, 993, "tls", 587, "starttls", "m.example.net"},
		{"imap_host = \"m.example.net\"\nimap_port = 143", 143, "starttls", 587, "starttls", "m.example.net"},
		{"imap_host = \"m.example.net\"\nimap_encryption = \"starttls\"\nsmtp_encryption = \"tls\"", 143, "starttls", 465, "tls", "m.example.net"},
		{"imap_host = \"127.0.0.1\"\nimap_port = 1143\nimap_encryption = \"none\"", 1143, "none", 587, "starttls", "127.0.0.1"},
	}
	for _, c := range cases {
		m := load(t, "[mail]\n"+c.toml+"\n").Mail
		if m.IMAPPort != c.imapPort || m.IMAPEncryption != c.imapEnc || m.SMTPPort != c.smtpPort || m.SMTPEncryption != c.smtpEnc || m.SMTPHost != c.wantSMTPHost {
			t.Errorf("%q: got %+v", c.toml, m)
		}
	}

	if m := load(t, "").Mail; m.IMAPHost != "" {
		t.Errorf("a config without a server got one: %+v", m)
	}
}
