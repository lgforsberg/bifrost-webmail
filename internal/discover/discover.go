package discover

import (
	"fmt"
	"net"
	"strings"
)

type ServerConfig struct {
	IMAPHost    string
	IMAPPort    int
	IMAPEncrypt string
	SMTPHost    string
	SMTPPort    int
	SMTPEncrypt string
}

// wellKnown maps domain suffixes to known IMAP/SMTP configs.
var wellKnown = map[string]ServerConfig{
	"gmail.com": {
		IMAPHost: "imap.gmail.com", IMAPPort: 993, IMAPEncrypt: "tls",
		SMTPHost: "smtp.gmail.com", SMTPPort: 587, SMTPEncrypt: "starttls",
	},
	"googlemail.com": {
		IMAPHost: "imap.gmail.com", IMAPPort: 993, IMAPEncrypt: "tls",
		SMTPHost: "smtp.gmail.com", SMTPPort: 587, SMTPEncrypt: "starttls",
	},
	"outlook.com": {
		IMAPHost: "outlook.office365.com", IMAPPort: 993, IMAPEncrypt: "tls",
		SMTPHost: "smtp.office365.com", SMTPPort: 587, SMTPEncrypt: "starttls",
	},
	"hotmail.com": {
		IMAPHost: "outlook.office365.com", IMAPPort: 993, IMAPEncrypt: "tls",
		SMTPHost: "smtp.office365.com", SMTPPort: 587, SMTPEncrypt: "starttls",
	},
	"yahoo.com": {
		IMAPHost: "imap.mail.yahoo.com", IMAPPort: 993, IMAPEncrypt: "tls",
		SMTPHost: "smtp.mail.yahoo.com", SMTPPort: 587, SMTPEncrypt: "starttls",
	},
	"fastmail.com": {
		IMAPHost: "imap.fastmail.com", IMAPPort: 993, IMAPEncrypt: "tls",
		SMTPHost: "smtp.fastmail.com", SMTPPort: 587, SMTPEncrypt: "starttls",
	},
}

var (
	mailHostDomains []string
	defaultIMAPHost string
	defaultSMTPHost string
)

// DefaultIMAPHost returns the configured local Mail Host IMAP hostname, if any.
func DefaultIMAPHost() string {
	return defaultIMAPHost
}

// Configure registers the domains served by a standalone Mail Host along with
// the IMAP/SMTP host clients should use.
func Configure(domains []string, imapHost, smtpHost string) {
	ih, sh := strings.TrimSpace(imapHost), strings.TrimSpace(smtpHost)
	if ih == "" {
		ih = sh
	}
	if sh == "" {
		sh = ih
	}
	defaultIMAPHost = ih
	defaultSMTPHost = sh

	for _, d := range domains {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "" {
			continue
		}
		mailHostDomains = append(mailHostDomains, d)
		if ih != "" {
			wellKnown[d] = ServerConfig{
				IMAPHost: ih, IMAPPort: 993, IMAPEncrypt: "tls",
				SMTPHost: sh, SMTPPort: 587, SMTPEncrypt: "starttls",
			}
		}
	}
}

// Discover attempts to find IMAP/SMTP settings for an email address.
func Discover(email string) (*ServerConfig, error) {
	parts := strings.SplitN(email, "@", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid email address")
	}
	domain := strings.ToLower(parts[1])

	if cfg, ok := wellKnown[domain]; ok {
		return &cfg, nil
	}

	// Try MX record lookup as a heuristic
	mxs, err := net.LookupMX(domain)
	if err == nil && len(mxs) > 0 {
		mx := strings.TrimSuffix(strings.ToLower(mxs[0].Host), ".")

		if defaultIMAPHost != "" && (mx == strings.ToLower(defaultIMAPHost) || strings.HasSuffix(mx, "."+strings.ToLower(defaultIMAPHost))) {
			return &ServerConfig{
				IMAPHost: defaultIMAPHost, IMAPPort: 993, IMAPEncrypt: "tls",
				SMTPHost: defaultSMTPHost, SMTPPort: 587, SMTPEncrypt: "starttls",
			}, nil
		}

		for suffix, cfg := range wellKnown {
			if strings.HasSuffix(mx, suffix) || strings.Contains(mx, strings.TrimSuffix(suffix, ".com")) {
				return &cfg, nil
			}
		}

		// Default guess: mail.domain
		return &ServerConfig{
			IMAPHost: "mail." + domain, IMAPPort: 993, IMAPEncrypt: "tls",
			SMTPHost: "mail." + domain, SMTPPort: 587, SMTPEncrypt: "starttls",
		}, nil
	}

	if defaultIMAPHost != "" {
		return &ServerConfig{
			IMAPHost: defaultIMAPHost, IMAPPort: 993, IMAPEncrypt: "tls",
			SMTPHost: defaultSMTPHost, SMTPPort: 587, SMTPEncrypt: "starttls",
		}, nil
	}

	return nil, fmt.Errorf("could not discover settings for %s", domain)
}

// IsMailHostDomain returns true if the email domain is served by this Mail Host.
func IsMailHostDomain(email string) bool {
	parts := strings.SplitN(email, "@", 2)
	if len(parts) != 2 {
		return false
	}
	domain := strings.ToLower(parts[1])
	for _, d := range mailHostDomains {
		if domain == d {
			return true
		}
	}
	return false
}
