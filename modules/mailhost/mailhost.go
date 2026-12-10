package mailhost

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lgforsberg/bifrost-webmail/internal/module"
)

type Module struct {
	apiAddr      string
	adminKey     string
	adminEmails  []string
	showSecurity bool
	webmailURL   string
	api          module.ModuleAPI
	client       *http.Client
}

func New(apiAddr, adminKey string, adminEmails []string, showSecurity bool, webmailURL string) *Module {
	return &Module{
		apiAddr:      apiAddr,
		adminKey:     adminKey,
		adminEmails:  adminEmails,
		showSecurity: showSecurity,
		webmailURL:   webmailURL,
		client:       &http.Client{Timeout: 10 * time.Second},
	}
}

// isAdmin reports whether the current request's account is an admin mailbox.
// Matching is trimmed + case-insensitive, mirroring findCurrentAccount.
func (m *Module) isAdmin(r *http.Request) bool {
	email := strings.TrimSpace(m.api.CurrentAccountEmail(r))
	if email == "" {
		return false
	}
	for _, a := range m.adminEmails {
		if strings.EqualFold(strings.TrimSpace(a), email) {
			return true
		}
	}
	return false
}

func (m *Module) ID() string   { return "mailhost" }
func (m *Module) Name() string { return "Mail Host" }

func (m *Module) Init(api module.ModuleAPI) {
	m.api = api
}

func (m *Module) IsAvailable() bool {
	if m.adminKey == "" {
		return false
	}
	resp, err := http.Get(m.apiAddr + "/health")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

func (m *Module) Routes() []module.Route {
	return []module.Route{
		{Pattern: "GET /modules/mailhost", Handler: m.handleDashboard},
		{Pattern: "GET /modules/mailhost/aliases", Handler: m.handleAliases},
		{Pattern: "POST /modules/mailhost/aliases", Handler: m.handleAddAlias, RequireCSRF: true},
		{Pattern: "POST /modules/mailhost/aliases/delete", Handler: m.handleDeleteAlias, RequireCSRF: true},
		{Pattern: "GET /modules/mailhost/quarantine", Handler: m.handleQuarantine},
		{Pattern: "POST /modules/mailhost/quarantine/{id}/release", Handler: m.handleReleaseQuarantine, RequireCSRF: true},
		{Pattern: "GET /modules/mailhost/security", Handler: m.handleSecurity},
		{Pattern: "POST /modules/mailhost/security", Handler: m.handleSaveSecurity, RequireCSRF: true},
		{Pattern: "POST /modules/mailhost/password", Handler: m.handleSelfPassword, RequireCSRF: true},

		// Admin console (gated server-side by isAdmin -> 404 for non-admins).
		{Pattern: "GET /modules/mailhost/admin", Handler: m.handleAdminAccounts},
		{Pattern: "POST /modules/mailhost/admin/accounts", Handler: m.handleAdminCreateAccount, RequireCSRF: true},
		{Pattern: "GET /modules/mailhost/admin/accounts/{id}", Handler: m.handleAdminAccountDetail},
		{Pattern: "POST /modules/mailhost/admin/accounts/{id}/password", Handler: m.handleAdminResetPassword, RequireCSRF: true},
		{Pattern: "POST /modules/mailhost/admin/accounts/{id}/delete", Handler: m.handleAdminDeleteAccount, RequireCSRF: true},
		{Pattern: "POST /modules/mailhost/admin/accounts/{id}/login-token", Handler: m.handleAdminLoginToken, RequireCSRF: true},
		{Pattern: "POST /modules/mailhost/admin/accounts/{id}/aliases", Handler: m.handleAdminAddAccountAlias, RequireCSRF: true},
		{Pattern: "POST /modules/mailhost/admin/accounts/{id}/aliases/delete", Handler: m.handleAdminDeleteAccountAlias, RequireCSRF: true},
		{Pattern: "POST /modules/mailhost/admin/accounts/{id}/security", Handler: m.handleAdminSaveAccountSecurity, RequireCSRF: true},
		{Pattern: "GET /modules/mailhost/admin/domains", Handler: m.handleAdminDomains},
		{Pattern: "POST /modules/mailhost/admin/domains", Handler: m.handleAdminAddDomain, RequireCSRF: true},
		{Pattern: "POST /modules/mailhost/admin/domains/{domain}/check", Handler: m.handleAdminCheckDomain, RequireCSRF: true},
		{Pattern: "POST /modules/mailhost/admin/domains/{domain}/delete", Handler: m.handleAdminDeleteDomain, RequireCSRF: true},
	}
}

func (m *Module) NavItems() []module.NavItem {
	return []module.NavItem{
		{Label: "Mail Host", Icon: "server", Path: "/modules/mailhost"},
	}
}

func (m *Module) SettingsPanels() []module.SettingsPanel {
	return []module.SettingsPanel{
		{Title: "Mail Host", TemplateKey: "mailhost_settings"},
	}
}

// --- Admin API client ---

// adminRequest creates an HTTP request to the mailhost-server with admin
// credentials and the current user's email for account identification.
func (m *Module) adminRequest(r *http.Request, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(method, m.apiAddr+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Admin-Key", m.adminKey)
	req.Header.Set("X-Account-Email", m.api.CurrentAccountEmail(r))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return m.client.Do(req)
}

// adminRequestAs is like adminRequest but targets an explicit account email
// (X-Account-Email), letting an admin manage any account's aliases/security.
func (m *Module) adminRequestAs(email, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(method, m.apiAddr+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Admin-Key", m.adminKey)
	req.Header.Set("X-Account-Email", email)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return m.client.Do(req)
}

// --- API response types ---

type accountInfo struct {
	ID             int64  `json:"id"`
	Address        string `json:"address"`
	LocalPart      string `json:"localPart"`
	Domain         string `json:"domain"`
	DisplayName    string `json:"displayName"`
	HeimdalEnabled bool   `json:"heimdalEnabled"`
	CreatedAt      string `json:"createdAt"`
	CustomerID     string `json:"customerID"`
}

type aliasInfo struct {
	ID              int64  `json:"id"`
	Address         string `json:"address"`
	TargetAccountID int64  `json:"targetAccountId"`
	CreatedAt       string `json:"createdAt"`
}

type quarantineEntry struct {
	QueueID    string `json:"queue_id"`
	Sender     string `json:"sender"`
	Recipients []struct {
		Address string `json:"address"`
	} `json:"recipients"`
	ArrivalTime float64 `json:"arrival_time"`
	MessageSize int64   `json:"message_size"`
}

type securitySettings struct {
	HeimdalEnabled    *bool  `json:"heimdal_enabled,omitempty"`
	InboundOnly       bool   `json:"inbound_only"`
	WhitelistInbound  string `json:"whitelist_inbound"`
	WhitelistOutbound string `json:"whitelist_outbound"`
}

// --- Helpers ---

// findCurrentAccount resolves the logged-in user's mailhost account
// by listing all admin accounts and matching on email address.
func (m *Module) findCurrentAccount(r *http.Request) (*accountInfo, error) {
	resp, err := m.adminRequest(r, "GET", "/admin/accounts", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("API returned %d: %s", resp.StatusCode, body)
	}

	var accounts []accountInfo
	if err := json.NewDecoder(resp.Body).Decode(&accounts); err != nil {
		return nil, err
	}

	email := m.api.CurrentAccountEmail(r)
	for i := range accounts {
		if strings.EqualFold(accounts[i].Address, email) {
			return &accounts[i], nil
		}
	}
	return nil, nil
}

func esc(s string) string { return html.EscapeString(s) }

func urlq(s string) string { return url.QueryEscape(s) }

// apiError extracts an {"error": "..."} message from an API response body,
// falling back to the status code.
func apiError(body []byte, status int) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error != "" {
		return e.Error
	}
	return fmt.Sprintf("API returned %d", status)
}

func tabClass(active, tab string) string {
	if active == tab {
		return "btn-primary"
	}
	return "btn-ghost"
}

func isHTMX(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true"
}

func redirectTo(w http.ResponseWriter, r *http.Request, url string) {
	if isHTMX(r) {
		w.Header().Set("HX-Redirect", url)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, url, http.StatusSeeOther)
}

// writePage renders a full standalone HTML page with module navigation.
// Modules don't have access to the template engine, so we render directly.
func (m *Module) writePage(w http.ResponseWriter, r *http.Request, title, activeTab, body string) {
	csrf := m.api.CSRFToken(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")

	var b strings.Builder
	b.WriteString(`<!DOCTYPE html>
<html lang="en" data-theme="dark">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>`)
	b.WriteString(esc(title))
	b.WriteString(` — Bifrost</title>
<link rel="stylesheet" href="/static/css/open-props.min.css">
<link rel="stylesheet" href="/static/css/tokens.css">
<link rel="stylesheet" href="/static/css/base.css">
<link rel="stylesheet" href="/static/css/layout.css">
<link rel="stylesheet" href="/static/css/components.css">
<link rel="icon" type="image/svg+xml" href="/static/img/bifrost_icon.svg">
<script src="/static/js/htmx.min.js"></script>
<meta name="csrf-token" content="`)
	b.WriteString(esc(csrf))
	b.WriteString(`">
<script>
(function() {
  var saved = localStorage.getItem('webmail-theme');
  if (saved) document.documentElement.setAttribute('data-theme', saved);
  else if (window.matchMedia && window.matchMedia('(prefers-color-scheme: light)').matches) document.documentElement.setAttribute('data-theme', 'light');
})();
</script>
<script>
document.addEventListener('DOMContentLoaded', function() {
  window.matchMedia('(prefers-color-scheme: light)').addEventListener('change', function(e) {
    if (!localStorage.getItem('webmail-theme')) document.documentElement.setAttribute('data-theme', e.matches ? 'light' : 'dark');
  });
  document.body.addEventListener('htmx:configRequest', function(e) {
    var csrf = document.querySelector('meta[name="csrf-token"]');
    if (csrf) e.detail.headers['X-CSRF-Token'] = csrf.getAttribute('content');
  });
});
</script>
<style>
body { overflow: auto; }
.mod-shell { max-width: 900px; margin: 0 auto; padding: 1.5rem; }
.mod-header { display: flex; align-items: center; gap: 1rem; margin-bottom: 1rem; }
.mod-title { font-size: var(--text-lg); font-weight: var(--weight-semibold); }
.mod-tabs { display: flex; gap: 0.25rem; margin-bottom: 1.5rem; padding-bottom: 0.75rem; border-bottom: 1px solid var(--border-subtle); }
.mod-tabs .btn { text-decoration: none; }
</style>
</head>
<body>
<div class="mod-shell">
  <div class="mod-header">
    <a href="/inbox" class="btn btn-ghost" style="text-decoration:none">← Inbox</a>
    <span class="mod-title">Mail Host</span>
  </div>
  <nav class="mod-tabs">
    <a href="/modules/mailhost" class="btn `)
	b.WriteString(tabClass(activeTab, "dashboard"))
	b.WriteString(`" style="text-decoration:none">Dashboard</a>
    <a href="/modules/mailhost/aliases" class="btn `)
	b.WriteString(tabClass(activeTab, "aliases"))
	b.WriteString(`" style="text-decoration:none">Aliases</a>
    <a href="/modules/mailhost/quarantine" class="btn `)
	b.WriteString(tabClass(activeTab, "quarantine"))
	b.WriteString(`" style="text-decoration:none">Quarantine</a>`)
	if m.showSecurity {
		b.WriteString(`
    <a href="/modules/mailhost/security" class="btn `)
		b.WriteString(tabClass(activeTab, "security"))
		b.WriteString(`" style="text-decoration:none">Security</a>`)
	}
	if m.isAdmin(r) {
		b.WriteString(`
    <a href="/modules/mailhost/admin" class="btn `)
		b.WriteString(tabClass(activeTab, "admin"))
		b.WriteString(`" style="text-decoration:none">Admin</a>`)
	}
	b.WriteString(`
  </nav>
  `)
	b.WriteString(body)
	b.WriteString(`
</div>
</body>
</html>`)

	io.WriteString(w, b.String())
}

func (m *Module) writeErrorPage(w http.ResponseWriter, r *http.Request, title, msg string) {
	body := `<div class="alert alert-error">` + esc(msg) + `</div>`
	m.writePage(w, r, title, "", body)
}

func writeRow(b *strings.Builder, label, value string) {
	b.WriteString(`<div class="settings-row"><span class="settings-label">`)
	b.WriteString(esc(label))
	b.WriteString(`</span><span class="settings-value">`)
	b.WriteString(esc(value))
	b.WriteString(`</span></div>`)
}

// --- Dashboard handler ---

func (m *Module) handleDashboard(w http.ResponseWriter, r *http.Request) {
	acct, err := m.findCurrentAccount(r)
	if err != nil {
		m.writeErrorPage(w, r, "Mail Host", "Failed to load account: "+err.Error())
		return
	}

	var body strings.Builder

	if acct == nil {
		body.WriteString(`<div class="empty-state">
<p class="empty-title">No Mail Host account found</p>
<p class="empty-desc">Your email address is not associated with a Mail Host account.</p>
</div>`)
	} else {
		heimdalStatus := "Disabled"
		if acct.HeimdalEnabled {
			heimdalStatus = "Enabled"
		}

		body.WriteString(`<div class="settings-view"><div class="settings-section"><h3>Account</h3>`)
		writeRow(&body, "Address", acct.Address)
		writeRow(&body, "Display Name", acct.DisplayName)
		writeRow(&body, "Domain", acct.Domain)
		writeRow(&body, "Heimdal Filter", heimdalStatus)
		writeRow(&body, "Created", acct.CreatedAt)
		body.WriteString(`</div>`)

		csrf := m.api.CSRFToken(r)
		if msg := r.URL.Query().Get("pw"); msg != "" {
			cls, text := "alert-error", "Password change failed: "+msg
			if msg == "ok" {
				cls, text = "alert-success", "Password changed."
			}
			body.WriteString(`<div class="alert ` + cls + `">` + esc(text) + `</div>`)
		}
		body.WriteString(`<div class="settings-section">
<h3>Change Password</h3>
<form method="POST" action="/modules/mailhost/password" style="max-width:420px">
  <input type="hidden" name="_csrf" value="`)
		body.WriteString(esc(csrf))
		body.WriteString(`">
  <div class="form-field" style="margin-bottom:0.75rem">
    <label for="pw-new">New password</label>
    <input type="password" id="pw-new" name="password" minlength="8" required autocomplete="new-password">
  </div>
  <div class="form-field" style="margin-bottom:0.75rem">
    <label for="pw-confirm">Confirm password</label>
    <input type="password" id="pw-confirm" name="confirm" minlength="8" required autocomplete="new-password">
  </div>
  <p style="font-size:var(--text-xs);color:var(--text-tertiary);margin:0 0 0.75rem 0">At least 8 characters. This updates your IMAP/SMTP login password.</p>
  <button type="submit" class="btn btn-primary">Change Password</button>
</form>
</div></div>`)
	}

	m.writePage(w, r, "Mail Host", "dashboard", body.String())
}

// handleSelfPassword lets the logged-in user set their own password.
func (m *Module) handleSelfPassword(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	password := r.FormValue("password")
	confirm := r.FormValue("confirm")
	if len(password) < 8 {
		redirectTo(w, r, "/modules/mailhost?pw="+urlq("must be at least 8 characters"))
		return
	}
	if password != confirm {
		redirectTo(w, r, "/modules/mailhost?pw="+urlq("passwords do not match"))
		return
	}

	payload, _ := json.Marshal(map[string]string{"password": password})
	resp, err := m.adminRequest(r, "POST", "/admin/account/password", strings.NewReader(string(payload)))
	if err != nil {
		redirectTo(w, r, "/modules/mailhost?pw="+urlq("request failed"))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		redirectTo(w, r, "/modules/mailhost?pw="+urlq(apiError(b, resp.StatusCode)))
		return
	}
	redirectTo(w, r, "/modules/mailhost?pw=ok")
}

// --- Alias handlers ---

func (m *Module) handleAliases(w http.ResponseWriter, r *http.Request) {
	acct, err := m.findCurrentAccount(r)
	if err != nil {
		m.writeErrorPage(w, r, "Aliases", "Failed to load account: "+err.Error())
		return
	}
	if acct == nil {
		m.writeErrorPage(w, r, "Aliases", "No Mail Host account found for your email.")
		return
	}

	resp, err := m.adminRequest(r, "GET", fmt.Sprintf("/accounts/%d/aliases", acct.ID), nil)
	if err != nil {
		m.writeErrorPage(w, r, "Aliases", "Failed to load aliases: "+err.Error())
		return
	}
	defer resp.Body.Close()

	var aliases []aliasInfo
	if resp.StatusCode == http.StatusOK {
		json.NewDecoder(resp.Body).Decode(&aliases)
	}

	csrf := m.api.CSRFToken(r)
	var body strings.Builder

	body.WriteString(`<div class="settings-view">
<div class="settings-section">
<h3>Add Alias</h3>
<form method="POST" action="/modules/mailhost/aliases" style="display:flex;gap:0.5rem;align-items:flex-end">
  <input type="hidden" name="_csrf" value="`)
	body.WriteString(esc(csrf))
	body.WriteString(`">
  <div class="form-field" style="flex:1;margin-bottom:0">
    <label for="alias-addr">Alias Address</label>
    <input type="text" id="alias-addr" name="address" placeholder="alias@domain.com" required>
  </div>
  <button type="submit" class="btn btn-primary">Add</button>
</form>
</div>

<div class="settings-section">
<h3>Current Aliases</h3>`)

	if len(aliases) == 0 {
		body.WriteString(`<p style="color:var(--text-tertiary);font-size:var(--text-sm)">No aliases configured.</p>`)
	} else {
		for _, a := range aliases {
			body.WriteString(`<div class="settings-row">
<span class="settings-label">`)
			body.WriteString(esc(a.Address))
			body.WriteString(`</span>
<form method="POST" action="/modules/mailhost/aliases/delete" style="margin:0">
  <input type="hidden" name="_csrf" value="`)
			body.WriteString(esc(csrf))
			body.WriteString(`">
  <input type="hidden" name="address" value="`)
			body.WriteString(esc(a.Address))
			body.WriteString(`">
  <button type="submit" class="btn btn-ghost btn-danger" onclick="return confirm('Remove this alias?')">Remove</button>
</form>
</div>`)
		}
	}

	body.WriteString(`</div></div>`)
	m.writePage(w, r, "Aliases", "aliases", body.String())
}

func (m *Module) handleAddAlias(w http.ResponseWriter, r *http.Request) {
	address := strings.TrimSpace(r.FormValue("address"))
	if address == "" {
		redirectTo(w, r, "/modules/mailhost/aliases")
		return
	}

	parts := strings.SplitN(address, "@", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		redirectTo(w, r, "/modules/mailhost/aliases")
		return
	}

	acct, err := m.findCurrentAccount(r)
	if err != nil || acct == nil {
		redirectTo(w, r, "/modules/mailhost/aliases")
		return
	}

	payload, _ := json.Marshal(map[string]string{
		"local_part": parts[0],
		"domain":     parts[1],
	})

	resp, err := m.adminRequest(r, "POST", fmt.Sprintf("/accounts/%d/aliases", acct.ID), strings.NewReader(string(payload)))
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}

	redirectTo(w, r, "/modules/mailhost/aliases")
}

func (m *Module) handleDeleteAlias(w http.ResponseWriter, r *http.Request) {
	address := strings.TrimSpace(r.FormValue("address"))
	if address == "" {
		redirectTo(w, r, "/modules/mailhost/aliases")
		return
	}

	acct, err := m.findCurrentAccount(r)
	if err != nil || acct == nil {
		redirectTo(w, r, "/modules/mailhost/aliases")
		return
	}

	// Look up alias ID by listing aliases and matching on address.
	resp, err := m.adminRequest(r, "GET", fmt.Sprintf("/accounts/%d/aliases", acct.ID), nil)
	if err != nil {
		redirectTo(w, r, "/modules/mailhost/aliases")
		return
	}
	defer resp.Body.Close()

	var aliases []aliasInfo
	json.NewDecoder(resp.Body).Decode(&aliases)

	for _, a := range aliases {
		if strings.EqualFold(a.Address, address) {
			delResp, delErr := m.adminRequest(r, "DELETE", fmt.Sprintf("/aliases/%d", a.ID), nil)
			if delErr == nil {
				io.Copy(io.Discard, delResp.Body)
				delResp.Body.Close()
			}
			break
		}
	}

	redirectTo(w, r, "/modules/mailhost/aliases")
}

// --- Quarantine handlers ---

func (m *Module) handleQuarantine(w http.ResponseWriter, r *http.Request) {
	resp, err := m.adminRequest(r, "GET", "/quarantine", nil)
	if err != nil {
		m.writeErrorPage(w, r, "Quarantine", "Failed to load quarantine: "+err.Error())
		return
	}
	defer resp.Body.Close()

	var entries []quarantineEntry
	if resp.StatusCode == http.StatusOK {
		json.NewDecoder(resp.Body).Decode(&entries)
	}

	csrf := m.api.CSRFToken(r)
	var body strings.Builder

	body.WriteString(`<div class="settings-view">
<div class="settings-section">
<h3>Quarantined Messages</h3>`)

	if len(entries) == 0 {
		body.WriteString(`<p style="color:var(--text-tertiary);font-size:var(--text-sm)">No quarantined messages.</p>`)
	} else {
		for _, e := range entries {
			rcpts := make([]string, len(e.Recipients))
			for i, rcpt := range e.Recipients {
				rcpts[i] = rcpt.Address
			}

			body.WriteString(`<div style="display:flex;align-items:center;justify-content:space-between;padding:0.625rem 0;border-bottom:1px solid var(--border-subtle)">
<div style="flex:1;min-width:0">
  <div style="font-size:var(--text-sm);color:var(--text-primary);overflow:hidden;text-overflow:ellipsis;white-space:nowrap">From: `)
			body.WriteString(esc(e.Sender))
			body.WriteString(`</div>
  <div style="font-size:var(--text-xs);color:var(--text-tertiary);overflow:hidden;text-overflow:ellipsis;white-space:nowrap">To: `)
			body.WriteString(esc(strings.Join(rcpts, ", ")))
			body.WriteString(`</div>
</div>
<form method="POST" action="/modules/mailhost/quarantine/`)
			body.WriteString(esc(e.QueueID))
			body.WriteString(`/release" style="margin:0;flex-shrink:0">
  <input type="hidden" name="_csrf" value="`)
			body.WriteString(esc(csrf))
			body.WriteString(`">
  <button type="submit" class="btn btn-ghost" onclick="return confirm('Release this message?')">Release</button>
</form>
</div>`)
		}
	}

	body.WriteString(`</div></div>`)
	m.writePage(w, r, "Quarantine", "quarantine", body.String())
}

func (m *Module) handleReleaseQuarantine(w http.ResponseWriter, r *http.Request) {
	queueID := r.PathValue("id")
	if queueID == "" {
		redirectTo(w, r, "/modules/mailhost/quarantine")
		return
	}

	resp, err := m.adminRequest(r, "POST", "/quarantine/"+queueID+"/release", nil)
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}

	redirectTo(w, r, "/modules/mailhost/quarantine")
}

// --- Security handlers ---

func (m *Module) handleSecurity(w http.ResponseWriter, r *http.Request) {
	if !m.showSecurity {
		http.NotFound(w, r)
		return
	}
	resp, err := m.adminRequest(r, "GET", "/admin/security", nil)
	if err != nil {
		m.writeErrorPage(w, r, "Security", "Failed to load security settings: "+err.Error())
		return
	}
	defer resp.Body.Close()

	var settings securitySettings
	if resp.StatusCode == http.StatusOK {
		json.NewDecoder(resp.Body).Decode(&settings)
	} else {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		m.writeErrorPage(w, r, "Security", fmt.Sprintf("API returned %d: %s", resp.StatusCode, body))
		return
	}

	csrf := m.api.CSRFToken(r)
	heimdalChecked := ""
	if settings.HeimdalEnabled != nil && *settings.HeimdalEnabled {
		heimdalChecked = " checked"
	}
	inboundChecked := ""
	if settings.InboundOnly {
		inboundChecked = " checked"
	}

	var body strings.Builder
	body.WriteString(`<div class="settings-view">
<div class="settings-section">
<h3>Security Settings</h3>
<form method="POST" action="/modules/mailhost/security">
  <input type="hidden" name="_csrf" value="`)
	body.WriteString(esc(csrf))
	body.WriteString(`">

  <div class="form-field" style="margin-bottom:1.25rem">
    <label style="display:flex;align-items:center;gap:0.5rem;cursor:pointer">
      <input type="checkbox" name="heimdal_enabled" value="1"`)
	body.WriteString(heimdalChecked)
	body.WriteString(`>
      Heimdal mail filter
    </label>
    <p style="font-size:var(--text-xs);color:var(--text-tertiary);margin:0.25rem 0 0 1.5rem">Scans inbound and outbound messages for spam, phishing, and policy violations.</p>
  </div>

  <div class="form-field" style="margin-bottom:1rem">
    <label style="display:flex;align-items:center;gap:0.5rem;cursor:pointer">
      <input type="checkbox" name="inbound_only" value="1"`)
	body.WriteString(inboundChecked)
	body.WriteString(`>
      Inbound only
    </label>
    <p style="font-size:var(--text-xs);color:var(--text-tertiary);margin:0.25rem 0 0 1.5rem">Disables outbound sending for this account.</p>
  </div>

  <div class="form-field" style="margin-bottom:1rem">
    <label for="sec-wl-in">Inbound whitelist</label>
    <textarea id="sec-wl-in" name="whitelist_inbound" rows="3" placeholder="user@example.com, other@example.com" style="width:100%;resize:vertical">`)
	body.WriteString(esc(settings.WhitelistInbound))
	body.WriteString(`</textarea>
    <p style="font-size:var(--text-xs);color:var(--text-tertiary);margin:0.25rem 0 0 0">Comma-separated email addresses allowed to send TO this account. Empty = all allowed.</p>
  </div>

  <div class="form-field" style="margin-bottom:1rem">
    <label for="sec-wl-out">Outbound whitelist</label>
    <textarea id="sec-wl-out" name="whitelist_outbound" rows="3" placeholder="user@example.com, other@example.com" style="width:100%;resize:vertical">`)
	body.WriteString(esc(settings.WhitelistOutbound))
	body.WriteString(`</textarea>
    <p style="font-size:var(--text-xs);color:var(--text-tertiary);margin:0.25rem 0 0 0">Comma-separated email addresses this account can send TO. Empty = all allowed.</p>
  </div>

  <button type="submit" class="btn btn-primary">Save</button>
</form>
</div>
</div>`)

	m.writePage(w, r, "Security", "security", body.String())
}

func (m *Module) handleSaveSecurity(w http.ResponseWriter, r *http.Request) {
	if !m.showSecurity {
		http.NotFound(w, r)
		return
	}
	r.ParseForm()

	heimdal := r.FormValue("heimdal_enabled") == "1"
	settings := securitySettings{
		HeimdalEnabled:    &heimdal,
		InboundOnly:       r.FormValue("inbound_only") == "1",
		WhitelistInbound:  strings.TrimSpace(r.FormValue("whitelist_inbound")),
		WhitelistOutbound: strings.TrimSpace(r.FormValue("whitelist_outbound")),
	}

	payload, _ := json.Marshal(settings)
	resp, err := m.adminRequest(r, "PUT", "/admin/security", strings.NewReader(string(payload)))
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}

	redirectTo(w, r, "/modules/mailhost/security")
}
