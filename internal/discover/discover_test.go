package discover

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
)

var own = ServerConfig{
	IMAPHost: "mail.example.net", IMAPPort: 993, IMAPEncrypt: "tls",
	SMTPHost: "mail.example.net", SMTPPort: 587, SMTPEncrypt: "starttls",
}

// testPolicy answers DNS from maps instead of the network.
func testPolicy(server ServerConfig, domains []string, allowOther bool, mx map[string]string, ips map[string]string) *Policy {
	p := New(server, domains, allowOther)
	p.lookupMX = func(_ context.Context, domain string) ([]*net.MX, error) {
		host, ok := mx[domain]
		if !ok {
			return nil, errors.New("no such domain")
		}
		return []*net.MX{{Host: host, Pref: 10}}, nil
	}
	p.lookupIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		ip, ok := ips[host]
		if !ok {
			return nil, errors.New("no such host")
		}
		return []netip.Addr{netip.MustParseAddr(ip)}, nil
	}
	return p
}

// By default nothing a visitor sends chooses the server: not the address's
// domain, and not server settings posted with it.
func TestResolveUsesOnlyTheConfiguredServer(t *testing.T) {
	p := testPolicy(own, []string{"example.net"}, false, nil, map[string]string{"evil.example.org": "93.184.216.34"})
	evil := &ServerConfig{IMAPHost: "evil.example.org", IMAPPort: 993, SMTPHost: "evil.example.org"}

	for _, email := range []string{"lg@example.net", "someone@gmail.com", "x@unknown.example"} {
		for _, custom := range []*ServerConfig{nil, evil} {
			got, err := p.Resolve(context.Background(), email, custom)
			if err != nil {
				t.Fatalf("%s: %v", email, err)
			}
			if got != own {
				t.Errorf("%s (custom %v): signed in to %+v, want the configured server", email, custom != nil, got)
			}
		}
	}
}

func TestResolveWithoutAServer(t *testing.T) {
	p := testPolicy(ServerConfig{}, nil, false, nil, nil)
	if _, err := p.Resolve(context.Background(), "lg@example.net", nil); !errors.Is(err, ErrNoServer) {
		t.Errorf("got %v, want ErrNoServer", err)
	}
	if p.HasServer() {
		t.Error("HasServer is true for a zero server")
	}
}

// With other servers allowed, the installation's own domains still cannot
// be pointed anywhere else.
func TestResolveOwnDomainIgnoresTypedServer(t *testing.T) {
	p := testPolicy(own, []string{"Example.NET"}, true, nil, map[string]string{"evil.example.org": "93.184.216.34"})
	evil := &ServerConfig{IMAPHost: "evil.example.org", IMAPPort: 993}

	got, err := p.Resolve(context.Background(), "lg@EXAMPLE.net", evil)
	if err != nil {
		t.Fatal(err)
	}
	if got != own {
		t.Errorf("own domain signed in to %+v", got)
	}
}

func TestResolveOtherServers(t *testing.T) {
	mx := map[string]string{
		"workspace.example":  "aspmx.l.google.com.",
		"office.example":     "office-example.mail.protection.outlook.com.",
		"hosted.example":     "mx1.mail.example.net.",
		"lookalike.example":  "mx.notgoogle.com.",
		"substring.example":  "google.com.attacker.example.",
		"selfhosted.example": "mx.selfhosted.example.",
	}
	p := testPolicy(own, []string{"example.net"}, true, mx, nil)

	cases := []struct {
		email string
		want  string // IMAP host, or "" for ErrUnknown
	}{
		{"a@gmail.com", "imap.gmail.com"},
		{"a@GMAIL.com", "imap.gmail.com"},
		{"a@outlook.com", "outlook.office365.com"},
		{"a@workspace.example", "imap.gmail.com"},
		{"a@office.example", "outlook.office365.com"},
		{"a@lookalike.example", ""},
		{"a@substring.example", ""},
		{"a@selfhosted.example", ""},
		{"a@nxdomain.example", ""},
		// A domain that merely contains a provider's name is not it.
		{"a@notgmail.com", ""},
		{"a@gmail.com.attacker.example", ""},
	}
	for _, c := range cases {
		got, err := p.Resolve(context.Background(), c.email, nil)
		if c.want == "" {
			if !errors.Is(err, ErrUnknown) {
				t.Errorf("%s: got %+v, %v; want ErrUnknown", c.email, got, err)
			}
			continue
		}
		if err != nil || got.IMAPHost != c.want {
			t.Errorf("%s: got %q, %v; want %q", c.email, got.IMAPHost, err, c.want)
		}
		if got.IMAPEncrypt == "none" || got.SMTPEncrypt == "none" {
			t.Errorf("%s: unencrypted", c.email)
		}
	}

	// A domain whose mail exchanger is under the installation's own server.
	p.Server.IMAPHost, p.Server.SMTPHost = "mail.example.net", "mail.example.net"
	got, err := p.Resolve(context.Background(), "a@hosted.example", nil)
	if err != nil || got != p.Server {
		t.Errorf("hosted domain: got %+v, %v", got, err)
	}
}

func TestTypedServerIsChecked(t *testing.T) {
	ips := map[string]string{
		"mail.other.example":   "93.184.216.34",
		"inside.other.example": "10.0.0.5",
		"loop.other.example":   "127.0.0.1",
		"meta.other.example":   "169.254.169.254",
	}
	p := testPolicy(own, []string{"example.net"}, true, nil, ips)

	good := []ServerConfig{
		{IMAPHost: "mail.other.example"},
		{IMAPHost: "Mail.Other.Example ", IMAPPort: 143, SMTPPort: 465},
		{IMAPHost: "93.184.216.34", IMAPPort: 993},
		// The installation's own server needs no lookup.
		{IMAPHost: "mail.example.net"},
	}
	for _, c := range good {
		got, err := p.Resolve(context.Background(), "a@other.example", &c)
		if err != nil {
			t.Errorf("%+v: %v", c, err)
			continue
		}
		if got.IMAPEncrypt == "none" || got.IMAPEncrypt == "" || got.SMTPEncrypt == "none" || got.SMTPEncrypt == "" {
			t.Errorf("%+v: encryption %q/%q", c, got.IMAPEncrypt, got.SMTPEncrypt)
		}
		if got.SMTPHost == "" || got.IMAPPort == 0 || got.SMTPPort == 0 {
			t.Errorf("%+v: not filled in: %+v", c, got)
		}
	}
	if got, _ := p.Resolve(context.Background(), "a@other.example", &ServerConfig{IMAPHost: "mail.other.example", IMAPPort: 143}); got.IMAPEncrypt != "starttls" {
		t.Errorf("port 143: encryption %q, want starttls", got.IMAPEncrypt)
	}

	bad := []ServerConfig{
		{IMAPHost: "inside.other.example"},
		{IMAPHost: "loop.other.example"},
		{IMAPHost: "meta.other.example"},
		{IMAPHost: "127.0.0.1"},
		{IMAPHost: "10.1.2.3"},
		{IMAPHost: "169.254.169.254"},
		{IMAPHost: "localhost"},
		{IMAPHost: "unresolvable.example"},
		{IMAPHost: "mail.other.example", IMAPPort: 22},
		{IMAPHost: "mail.other.example", IMAPPort: 6379},
		{IMAPHost: "mail.other.example", SMTPPort: 80},
		{IMAPHost: "mail.other.example", SMTPHost: "inside.other.example"},
		{IMAPHost: "mail.other.example/path"},
		{IMAPHost: "user@mail.other.example"},
		{IMAPHost: "mail.other.example:993"},
		{IMAPHost: "[::1]"},
	}
	for _, c := range bad {
		if got, err := p.Resolve(context.Background(), "a@other.example", &c); !errors.Is(err, ErrBadServer) {
			t.Errorf("%+v: got %+v, %v; want ErrBadServer", c, got, err)
		}
	}
}

func TestBadAddresses(t *testing.T) {
	p := testPolicy(own, nil, false, nil, nil)
	for _, email := range []string{"", "lg", "@example.net", "lg@", "lg @example.net", "a@b\r\nBcc: x@y", "a@b,c@d", "<a@b>"} {
		if _, err := p.Resolve(context.Background(), email, nil); !errors.Is(err, ErrBadAddress) {
			t.Errorf("%q: got %v, want ErrBadAddress", email, err)
		}
	}
}

func TestPermits(t *testing.T) {
	strict := testPolicy(own, nil, false, nil, nil)
	if !strict.Permits("MAIL.example.net", 993, "mail.example.net") {
		t.Error("the configured server is not permitted")
	}
	for _, c := range []struct {
		imap string
		port int
		smtp string
	}{
		{"evil.example.org", 993, "mail.example.net"},
		{"mail.example.net", 143, "mail.example.net"},
		{"mail.example.net", 993, "evil.example.org"},
		{"", 0, ""},
	} {
		if strict.Permits(c.imap, c.port, c.smtp) {
			t.Errorf("%+v permitted under the default policy", c)
		}
	}
	if testPolicy(ServerConfig{}, nil, false, nil, nil).Permits("", 0, "") {
		t.Error("an installation without a server permits an empty one")
	}
	if !testPolicy(own, nil, true, nil, nil).Permits("imap.gmail.com", 993, "smtp.gmail.com") {
		t.Error("other servers are allowed but one is not permitted")
	}
}
