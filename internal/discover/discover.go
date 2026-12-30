// Package discover decides which mail server an address signs in to.
//
// An installation serves one mail server, named in the config. By default
// that is the only server there is: whatever a visitor sends, the webmail
// connects nowhere else. With allow_other_servers the webmail also works as
// a client for other providers. Then it recognises a few large providers by
// exact domain or by their mail exchangers, and lets people type a server
// themselves, which is checked: mail ports only, encrypted only, and only
// hosts on the public internet.
package discover

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/lgforsberg/bifrost-webmail/internal/netguard"
)

// ServerConfig is where and how to reach an account's mail.
type ServerConfig struct {
	IMAPHost    string
	IMAPPort    int
	IMAPEncrypt string
	SMTPHost    string
	SMTPPort    int
	SMTPEncrypt string
}

var (
	// ErrNoServer means the installation names no mail server and does not
	// allow others, so nobody can sign in.
	ErrNoServer = errors.New("no mail server is configured")
	// ErrUnknown means the server for an address could not be worked out.
	ErrUnknown = errors.New("could not find the mail server for this address")
	// ErrBadServer means typed server settings were refused.
	ErrBadServer = errors.New("these server settings are not allowed")
	// ErrBadAddress means the email address is not one.
	ErrBadAddress = errors.New("not an email address")
)

func provider(imap, smtp string) ServerConfig {
	return ServerConfig{
		IMAPHost: imap, IMAPPort: 993, IMAPEncrypt: "tls",
		SMTPHost: smtp, SMTPPort: 587, SMTPEncrypt: "starttls",
	}
}

var (
	gmail     = provider("imap.gmail.com", "smtp.gmail.com")
	microsoft = provider("outlook.office365.com", "smtp.office365.com")
	yahoo     = provider("imap.mail.yahoo.com", "smtp.mail.yahoo.com")
	fastmail  = provider("imap.fastmail.com", "smtp.fastmail.com")
)

// byDomain maps an address's exact domain to its provider.
var byDomain = map[string]ServerConfig{
	"gmail.com":      gmail,
	"googlemail.com": gmail,
	"outlook.com":    microsoft,
	"hotmail.com":    microsoft,
	"yahoo.com":      yahoo,
	"fastmail.com":   fastmail,
}

// byMX maps the domain a provider's mail exchangers live under to the
// provider. A mail exchanger matches when it is that domain or a name
// below it, never on a mere substring.
var byMX = map[string]ServerConfig{
	"google.com":                  gmail,
	"googlemail.com":              gmail,
	"mail.protection.outlook.com": microsoft,
	"olc.protection.outlook.com":  microsoft,
	"yahoodns.net":                yahoo,
	"messagingengine.com":         fastmail,
}

// Policy is an installation's answer to "where may people sign in".
type Policy struct {
	// Server is the installation's own mail server. Zero if none is named.
	Server ServerConfig
	// Domains always use Server, whatever the person typed.
	Domains []string
	// AllowOther lets people sign in to other servers too.
	AllowOther bool

	// Hooks for tests.
	lookupMX func(ctx context.Context, domain string) ([]*net.MX, error)
	lookupIP func(ctx context.Context, host string) ([]netip.Addr, error)
}

// New builds a Policy. A zero server with allowOther false means nobody can
// sign in; HasServer tells.
func New(server ServerConfig, domains []string, allowOther bool) *Policy {
	p := &Policy{Server: server, AllowOther: allowOther}
	for _, d := range domains {
		if d = strings.ToLower(strings.TrimSpace(d)); d != "" {
			p.Domains = append(p.Domains, d)
		}
	}
	p.lookupMX = net.DefaultResolver.LookupMX
	p.lookupIP = func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}
	return p
}

// HasServer reports whether the installation names a mail server.
func (p *Policy) HasServer() bool { return p.Server.IMAPHost != "" }

// Resolve returns the server an address signs in to. custom is what the
// person typed under "Server settings", or nil. It is ignored unless other
// servers are allowed, and always ignored for the installation's own
// domains.
func (p *Policy) Resolve(ctx context.Context, email string, custom *ServerConfig) (ServerConfig, error) {
	domain, err := addressDomain(email)
	if err != nil {
		return ServerConfig{}, err
	}

	if !p.AllowOther {
		if !p.HasServer() {
			return ServerConfig{}, ErrNoServer
		}
		return p.Server, nil
	}

	if p.HasServer() {
		for _, d := range p.Domains {
			if d == domain {
				return p.Server, nil
			}
		}
	}

	if custom != nil && custom.IMAPHost != "" {
		return p.checkCustom(ctx, *custom)
	}

	if cfg, ok := byDomain[domain]; ok {
		return cfg, nil
	}

	// A lookup that fails settles nothing. Guessing here would send the
	// password to a server the person never chose.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	mxs, err := p.lookupMX(ctx, domain)
	if err != nil || len(mxs) == 0 {
		return ServerConfig{}, ErrUnknown
	}
	mx := strings.TrimSuffix(strings.ToLower(mxs[0].Host), ".")
	if p.HasServer() && under(mx, p.Server.IMAPHost) {
		return p.Server, nil
	}
	for suffix, cfg := range byMX {
		if under(mx, suffix) {
			return cfg, nil
		}
	}
	return ServerConfig{}, ErrUnknown
}

// Permits reports whether an existing session's server is still one this
// installation signs people in to. Sessions made under a looser policy stop
// working when the policy tightens.
func (p *Policy) Permits(imapHost string, imapPort int, smtpHost string) bool {
	if p.AllowOther {
		return true
	}
	return p.HasServer() &&
		strings.EqualFold(imapHost, p.Server.IMAPHost) && imapPort == p.Server.IMAPPort &&
		strings.EqualFold(smtpHost, p.Server.SMTPHost)
}

// under reports whether host is domain or a name below it.
func under(host, domain string) bool {
	domain = strings.ToLower(strings.TrimSuffix(domain, "."))
	return domain != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}

// The ports mail is served on. Anything else is not a mail server as far as
// a typed setting goes, which keeps the form from being used to probe other
// services.
var (
	imapPorts = map[int]string{993: "tls", 143: "starttls"}
	smtpPorts = map[int]string{465: "tls", 587: "starttls", 25: "starttls", 2525: "starttls"}
)

// checkCustom vets server settings a person typed, and fills in the rest.
// Encryption follows from the port and is never off.
func (p *Policy) checkCustom(ctx context.Context, c ServerConfig) (ServerConfig, error) {
	c.IMAPHost = strings.ToLower(strings.TrimSpace(c.IMAPHost))
	c.SMTPHost = strings.ToLower(strings.TrimSpace(c.SMTPHost))
	if c.SMTPHost == "" {
		c.SMTPHost = c.IMAPHost
	}
	if c.IMAPPort == 0 {
		c.IMAPPort = 993
	}
	if c.SMTPPort == 0 {
		c.SMTPPort = 587
	}

	var ok bool
	if c.IMAPEncrypt, ok = imapPorts[c.IMAPPort]; !ok {
		return ServerConfig{}, fmt.Errorf("%w: IMAP port %d (use 993 or 143)", ErrBadServer, c.IMAPPort)
	}
	if c.SMTPEncrypt, ok = smtpPorts[c.SMTPPort]; !ok {
		return ServerConfig{}, fmt.Errorf("%w: SMTP port %d (use 465 or 587)", ErrBadServer, c.SMTPPort)
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, host := range []string{c.IMAPHost, c.SMTPHost} {
		if err := p.checkHost(ctx, host); err != nil {
			return ServerConfig{}, err
		}
	}
	return c, nil
}

// checkHost refuses a host that is not a plain name on the public internet.
// The installation's own server is exempt: its operator chose it.
//
// The name is resolved here and again when the mail library connects, so a
// name that answers differently the second time gets past this check. What
// such a name can reach is limited to the mail ports above, over TLS, and
// the answer it gets back is "wrong password" or not; it is a narrowing,
// not a wall, and the reason allow_other_servers is off by default.
func (p *Policy) checkHost(ctx context.Context, host string) error {
	if p.HasServer() && (host == strings.ToLower(p.Server.IMAPHost) || host == strings.ToLower(p.Server.SMTPHost)) {
		return nil
	}
	if host == "" || len(host) > 253 || strings.ContainsAny(host, " \t\r\n/\\@?#%:[]") {
		return fmt.Errorf("%w: %q is not a host name", ErrBadServer, host)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !netguard.IsPublic(ip) {
			return fmt.Errorf("%w: %s is not on the public internet", ErrBadServer, host)
		}
		return nil
	}
	ips, err := p.lookupIP(ctx, host)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("%w: %s does not resolve", ErrBadServer, host)
	}
	for _, ip := range ips {
		if !netguard.IsPublic(ip) {
			return fmt.Errorf("%w: %s is not on the public internet", ErrBadServer, host)
		}
	}
	return nil
}

// addressDomain returns the lower-cased domain of a bare email address, and
// an error for anything that is not one.
func addressDomain(email string) (string, error) {
	at := strings.LastIndexByte(email, '@')
	if at <= 0 || at == len(email)-1 || len(email) > 254 {
		return "", ErrBadAddress
	}
	for _, c := range email {
		if c <= ' ' || c == 0x7f || c == '<' || c == '>' || c == ',' || c == ';' {
			return "", ErrBadAddress
		}
	}
	domain := strings.ToLower(email[at+1:])
	if strings.ContainsAny(domain, "@/\\") {
		return "", ErrBadAddress
	}
	return domain, nil
}
