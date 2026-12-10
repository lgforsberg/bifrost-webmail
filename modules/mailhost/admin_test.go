package mailhost

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

type fakeAPI struct{ email string }

func (f fakeAPI) CurrentAccountEmail(r *http.Request) string { return f.email }
func (f fakeAPI) IsMailHostAccount(r *http.Request) bool     { return true }
func (f fakeAPI) CSRFToken(r *http.Request) string           { return "csrf" }

// TestAdminRoutesRejectNonAdmin is the core authorization-boundary test: a
// mailbox that is not in admin_emails must get 404 on every admin route,
// regardless of whether it knows the URL. Hiding the nav is not enough.
func TestAdminRoutesRejectNonAdmin(t *testing.T) {
	m := New("http://127.0.0.1:0", "key", []string{"admin@example.com"}, true, "https://wm")
	m.Init(fakeAPI{email: "user@example.com"})

	cases := []struct {
		name   string
		h      http.HandlerFunc
		id     string
		domain string
	}{
		{"accounts", m.handleAdminAccounts, "", ""},
		{"create", m.handleAdminCreateAccount, "", ""},
		{"detail", m.handleAdminAccountDetail, "1", ""},
		{"reset-password", m.handleAdminResetPassword, "1", ""},
		{"delete-account", m.handleAdminDeleteAccount, "1", ""},
		{"login-token", m.handleAdminLoginToken, "1", ""},
		{"alias-add", m.handleAdminAddAccountAlias, "1", ""},
		{"alias-delete", m.handleAdminDeleteAccountAlias, "1", ""},
		{"security", m.handleAdminSaveAccountSecurity, "1", ""},
		{"domains", m.handleAdminDomains, "", ""},
		{"domain-add", m.handleAdminAddDomain, "", ""},
		{"domain-check", m.handleAdminCheckDomain, "", "example.com"},
		{"domain-delete", m.handleAdminDeleteDomain, "", "example.com"},
	}

	for _, c := range cases {
		req := httptest.NewRequest("POST", "/x", nil)
		if c.id != "" {
			req.SetPathValue("id", c.id)
		}
		if c.domain != "" {
			req.SetPathValue("domain", c.domain)
		}
		rec := httptest.NewRecorder()
		c.h(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: expected 404 for non-admin, got %d", c.name, rec.Code)
		}
	}
}

func TestAdminAccountsAllowsAdmin(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("[]"))
	}))
	defer stub.Close()

	m := New(stub.URL, "key", []string{"admin@example.com"}, true, "https://wm")
	m.Init(fakeAPI{email: "admin@example.com"})

	req := httptest.NewRequest("GET", "/modules/mailhost/admin", nil)
	rec := httptest.NewRecorder()
	m.handleAdminAccounts(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin, got %d", rec.Code)
	}
}

func TestIsAdminCaseInsensitive(t *testing.T) {
	m := New("http://127.0.0.1:0", "key", []string{" Admin@Example.com "}, true, "")
	m.Init(fakeAPI{email: "admin@example.com"})
	req := httptest.NewRequest("GET", "/x", nil)
	if !m.isAdmin(req) {
		t.Error("expected case-insensitive/trimmed admin match")
	}

	m.Init(fakeAPI{email: "someoneelse@example.com"})
	if m.isAdmin(req) {
		t.Error("expected non-admin to not match")
	}
}
