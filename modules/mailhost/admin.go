package mailhost

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// This file implements the in-webmail admin console. Every handler is gated by
// requireAdminUI, which returns 404 for non-admin mailboxes — hiding the nav is
// not sufficient, this is the authorization boundary.

type domainInfo struct {
	Domain string `json:"domain"`
	Type   string `json:"type"`
	Status string `json:"status"`
}

type serverEndpoint struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Encryption string `json:"encryption"`
	Login      string `json:"login"`
}

type createAccountResult struct {
	ID       int64          `json:"id"`
	Address  string         `json:"address"`
	Password string         `json:"password"`
	IMAP     serverEndpoint `json:"imap"`
	SMTP     serverEndpoint `json:"smtp"`
}

// requireAdminUI enforces the admin gate. Returns false (and writes 404) when
// the current account is not an admin.
func (m *Module) requireAdminUI(w http.ResponseWriter, r *http.Request) bool {
	if !m.isAdmin(r) {
		http.NotFound(w, r)
		return false
	}
	return true
}

func (m *Module) fetchAccounts(r *http.Request) ([]accountInfo, error) {
	resp, err := m.adminRequest(r, "GET", "/admin/accounts", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("%s", apiError(b, resp.StatusCode))
	}
	var accounts []accountInfo
	json.NewDecoder(resp.Body).Decode(&accounts)
	return accounts, nil
}

func (m *Module) fetchDomains(r *http.Request) []domainInfo {
	resp, err := m.adminRequest(r, "GET", "/admin/domains", nil)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var domains []domainInfo
	json.NewDecoder(resp.Body).Decode(&domains)
	return domains
}

func (m *Module) getAccountByID(r *http.Request, id string) (*accountInfo, error) {
	resp, err := m.adminRequest(r, "GET", "/admin/accounts/"+id, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("%s", apiError(b, resp.StatusCode))
	}
	var acct accountInfo
	if err := json.NewDecoder(resp.Body).Decode(&acct); err != nil {
		return nil, err
	}
	return &acct, nil
}

// --- Accounts ---

func (m *Module) handleAdminAccounts(w http.ResponseWriter, r *http.Request) {
	if !m.requireAdminUI(w, r) {
		return
	}

	accounts, err := m.fetchAccounts(r)
	if err != nil {
		m.writeErrorPage(w, r, "Admin", "Failed to load accounts: "+err.Error())
		return
	}
	domains := m.fetchDomains(r)
	csrf := m.api.CSRFToken(r)

	var body strings.Builder
	if notice := r.URL.Query().Get("notice"); notice != "" {
		body.WriteString(`<div class="alert alert-success">` + esc(notice) + `</div>`)
	}
	if e := r.URL.Query().Get("err"); e != "" {
		body.WriteString(`<div class="alert alert-error">` + esc(e) + `</div>`)
	}

	body.WriteString(`<div class="settings-view">
<div class="settings-section">
<h3>Create Account</h3>`)
	if len(domains) == 0 {
		body.WriteString(`<p style="color:var(--text-tertiary);font-size:var(--text-sm)">No domains configured yet. <a href="/modules/mailhost/admin/domains">Add a domain</a> first.</p>`)
	} else {
		body.WriteString(`<form method="POST" action="/modules/mailhost/admin/accounts">
  <input type="hidden" name="_csrf" value="`)
		body.WriteString(esc(csrf))
		body.WriteString(`">
  <div style="display:flex;gap:0.5rem;align-items:flex-end;flex-wrap:wrap">
    <div class="form-field" style="flex:1;min-width:160px;margin-bottom:0">
      <label for="acct-local">Local part</label>
      <input type="text" id="acct-local" name="local_part" placeholder="alice" required>
    </div>
    <div class="form-field" style="margin-bottom:0">
      <label for="acct-domain">Domain</label>
      <select id="acct-domain" name="domain" required>`)
		for _, d := range domains {
			body.WriteString(`<option value="` + esc(d.Domain) + `">` + esc(d.Domain) + `</option>`)
		}
		body.WriteString(`</select>
    </div>
    <div class="form-field" style="flex:1;min-width:160px;margin-bottom:0">
      <label for="acct-display">Display name</label>
      <input type="text" id="acct-display" name="display_name" placeholder="Alice">
    </div>
    <button type="submit" class="btn btn-primary">Create</button>
  </div>
  <p style="font-size:var(--text-xs);color:var(--text-tertiary);margin:0.5rem 0 0 0">Tenancy: <input type="text" name="customer_id" value="default" style="width:140px;display:inline-block"> (grouping label, optional)</p>
</form>`)
	}
	body.WriteString(`</div>`)

	body.WriteString(`<div class="settings-section"><h3>Accounts</h3>`)
	if len(accounts) == 0 {
		body.WriteString(`<p style="color:var(--text-tertiary);font-size:var(--text-sm)">No accounts yet.</p>`)
	} else {
		for _, a := range accounts {
			body.WriteString(`<div class="settings-row"><span class="settings-label"><a href="/modules/mailhost/admin/accounts/`)
			body.WriteString(strconv.FormatInt(a.ID, 10))
			body.WriteString(`">`)
			body.WriteString(esc(a.Address))
			body.WriteString(`</a></span><span class="settings-value">`)
			body.WriteString(esc(a.CustomerID))
			body.WriteString(`</span></div>`)
		}
	}
	body.WriteString(`</div></div>`)

	m.writePage(w, r, "Admin", "admin", body.String())
}

func (m *Module) handleAdminCreateAccount(w http.ResponseWriter, r *http.Request) {
	if !m.requireAdminUI(w, r) {
		return
	}
	r.ParseForm()
	local := strings.ToLower(strings.TrimSpace(r.FormValue("local_part")))
	domain := strings.ToLower(strings.TrimSpace(r.FormValue("domain")))
	display := strings.TrimSpace(r.FormValue("display_name"))
	customerID := strings.TrimSpace(r.FormValue("customer_id"))
	if customerID == "" {
		customerID = "default"
	}
	if local == "" || domain == "" {
		redirectTo(w, r, "/modules/mailhost/admin?err="+urlq("local part and domain are required"))
		return
	}

	// Validate the domain is one we actually serve, so we don't create a dead mailbox.
	valid := false
	for _, d := range m.fetchDomains(r) {
		if strings.EqualFold(d.Domain, domain) {
			valid = true
			break
		}
	}
	if !valid {
		redirectTo(w, r, "/modules/mailhost/admin?err="+urlq("unknown domain: "+domain))
		return
	}

	payload, _ := json.Marshal(map[string]string{
		"customerID":  customerID,
		"localPart":   local,
		"domain":      domain,
		"displayName": display,
	})
	resp, err := m.adminRequest(r, "POST", "/admin/accounts", strings.NewReader(string(payload)))
	if err != nil {
		redirectTo(w, r, "/modules/mailhost/admin?err="+urlq("request failed"))
		return
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusCreated {
		redirectTo(w, r, "/modules/mailhost/admin?err="+urlq(apiError(data, resp.StatusCode)))
		return
	}

	var res createAccountResult
	json.Unmarshal(data, &res)
	csrf := m.api.CSRFToken(r)

	// Render credentials inline once (do NOT redirect — the password is only here).
	var body strings.Builder
	body.WriteString(`<div class="alert alert-success">Account created. Copy the password now — it is shown only once.</div>
<div class="settings-view"><div class="settings-section"><h3>New Account</h3>`)
	writeRow(&body, "Address", res.Address)
	writeRow(&body, "Password", res.Password)
	writeRow(&body, "IMAP", fmt.Sprintf("%s:%d (%s)", res.IMAP.Host, res.IMAP.Port, res.IMAP.Encryption))
	writeRow(&body, "SMTP", fmt.Sprintf("%s:%d (%s)", res.SMTP.Host, res.SMTP.Port, res.SMTP.Encryption))
	body.WriteString(`</div>
<div class="settings-section">
<form method="POST" action="/modules/mailhost/admin/accounts/`)
	body.WriteString(strconv.FormatInt(res.ID, 10))
	body.WriteString(`/login-token" style="display:inline-block;margin-right:0.5rem">
  <input type="hidden" name="_csrf" value="`)
	body.WriteString(esc(csrf))
	body.WriteString(`">
  <button type="submit" class="btn btn-ghost">Generate one-time login link</button>
</form>
<a href="/modules/mailhost/admin" class="btn btn-primary" style="text-decoration:none">Done</a>
</div></div>`)

	m.writePage(w, r, "Admin", "admin", body.String())
}

func (m *Module) handleAdminAccountDetail(w http.ResponseWriter, r *http.Request) {
	if !m.requireAdminUI(w, r) {
		return
	}
	id := r.PathValue("id")
	acct, err := m.getAccountByID(r, id)
	if err != nil {
		m.writeErrorPage(w, r, "Admin", "Failed to load account: "+err.Error())
		return
	}
	csrf := m.api.CSRFToken(r)

	// Aliases for this account.
	var aliases []aliasInfo
	if resp, err := m.adminRequestAs(acct.Address, "GET", "/admin/aliases", nil); err == nil {
		if resp.StatusCode == http.StatusOK {
			json.NewDecoder(resp.Body).Decode(&aliases)
		}
		resp.Body.Close()
	}

	var body strings.Builder
	if notice := r.URL.Query().Get("notice"); notice != "" {
		body.WriteString(`<div class="alert alert-success">` + esc(notice) + `</div>`)
	}
	if e := r.URL.Query().Get("err"); e != "" {
		body.WriteString(`<div class="alert alert-error">` + esc(e) + `</div>`)
	}

	body.WriteString(`<div class="mod-header"><a href="/modules/mailhost/admin" class="btn btn-ghost" style="text-decoration:none">← Accounts</a></div>`)
	body.WriteString(`<div class="settings-view"><div class="settings-section"><h3>`)
	body.WriteString(esc(acct.Address))
	body.WriteString(`</h3>`)
	writeRow(&body, "Display Name", acct.DisplayName)
	writeRow(&body, "Tenancy", acct.CustomerID)
	writeRow(&body, "Created", acct.CreatedAt)
	body.WriteString(`</div>`)

	// Account actions.
	body.WriteString(`<div class="settings-section"><h3>Actions</h3><div style="display:flex;gap:0.5rem;flex-wrap:wrap">`)
	body.WriteString(`<form method="POST" action="/modules/mailhost/admin/accounts/` + esc(id) + `/password" style="margin:0">
  <input type="hidden" name="_csrf" value="` + esc(csrf) + `">
  <button type="submit" class="btn btn-ghost" onclick="return confirm('Reset password? A new random password will be shown once.')">Reset password</button>
</form>`)
	body.WriteString(`<form method="POST" action="/modules/mailhost/admin/accounts/` + esc(id) + `/login-token" style="margin:0">
  <input type="hidden" name="_csrf" value="` + esc(csrf) + `">
  <button type="submit" class="btn btn-ghost">Login link</button>
</form>`)
	body.WriteString(`<form method="POST" action="/modules/mailhost/admin/accounts/` + esc(id) + `/delete" style="margin:0">
  <input type="hidden" name="_csrf" value="` + esc(csrf) + `">
  <button type="submit" class="btn btn-ghost btn-danger" onclick="return confirm('Delete this account permanently?')">Delete account</button>
</form>`)
	body.WriteString(`</div></div>`)

	// Aliases.
	body.WriteString(`<div class="settings-section"><h3>Aliases</h3>
<form method="POST" action="/modules/mailhost/admin/accounts/` + esc(id) + `/aliases" style="display:flex;gap:0.5rem;align-items:flex-end;margin-bottom:1rem">
  <input type="hidden" name="_csrf" value="` + esc(csrf) + `">
  <div class="form-field" style="flex:1;margin-bottom:0">
    <label>Alias address</label>
    <input type="text" name="address" placeholder="alias@domain.com" required>
  </div>
  <button type="submit" class="btn btn-primary">Add</button>
</form>`)
	if len(aliases) == 0 {
		body.WriteString(`<p style="color:var(--text-tertiary);font-size:var(--text-sm)">No aliases.</p>`)
	} else {
		for _, a := range aliases {
			body.WriteString(`<div class="settings-row"><span class="settings-label">` + esc(a.Address) + `</span>
<form method="POST" action="/modules/mailhost/admin/accounts/` + esc(id) + `/aliases/delete" style="margin:0">
  <input type="hidden" name="_csrf" value="` + esc(csrf) + `">
  <input type="hidden" name="alias_id" value="` + strconv.FormatInt(a.ID, 10) + `">
  <button type="submit" class="btn btn-ghost btn-danger" onclick="return confirm('Remove this alias?')">Remove</button>
</form></div>`)
		}
	}
	body.WriteString(`</div>`)

	// Security (optional).
	if m.showSecurity {
		var sec securitySettings
		if resp, err := m.adminRequestAs(acct.Address, "GET", "/admin/security", nil); err == nil {
			if resp.StatusCode == http.StatusOK {
				json.NewDecoder(resp.Body).Decode(&sec)
			}
			resp.Body.Close()
		}
		heimdalChecked := ""
		if sec.HeimdalEnabled != nil && *sec.HeimdalEnabled {
			heimdalChecked = " checked"
		}
		inboundChecked := ""
		if sec.InboundOnly {
			inboundChecked = " checked"
		}
		body.WriteString(`<div class="settings-section"><h3>Security</h3>
<form method="POST" action="/modules/mailhost/admin/accounts/` + esc(id) + `/security">
  <input type="hidden" name="_csrf" value="` + esc(csrf) + `">
  <div class="form-field" style="margin-bottom:1rem"><label style="display:flex;align-items:center;gap:0.5rem;cursor:pointer">
    <input type="checkbox" name="heimdal_enabled" value="1"` + heimdalChecked + `> Heimdal mail filter</label></div>
  <div class="form-field" style="margin-bottom:1rem"><label style="display:flex;align-items:center;gap:0.5rem;cursor:pointer">
    <input type="checkbox" name="inbound_only" value="1"` + inboundChecked + `> Inbound only</label></div>
  <div class="form-field" style="margin-bottom:1rem"><label>Inbound whitelist</label>
    <textarea name="whitelist_inbound" rows="2" style="width:100%;resize:vertical">` + esc(sec.WhitelistInbound) + `</textarea></div>
  <div class="form-field" style="margin-bottom:1rem"><label>Outbound whitelist</label>
    <textarea name="whitelist_outbound" rows="2" style="width:100%;resize:vertical">` + esc(sec.WhitelistOutbound) + `</textarea></div>
  <button type="submit" class="btn btn-primary">Save security</button>
</form></div>`)
	}

	body.WriteString(`</div>`)
	m.writePage(w, r, "Admin", "admin", body.String())
}

func (m *Module) handleAdminResetPassword(w http.ResponseWriter, r *http.Request) {
	if !m.requireAdminUI(w, r) {
		return
	}
	id := r.PathValue("id")
	resp, err := m.adminRequest(r, "POST", "/admin/accounts/"+id+"/password", nil)
	if err != nil {
		redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id+"?err="+urlq("request failed"))
		return
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id+"?err="+urlq(apiError(data, resp.StatusCode)))
		return
	}
	var out struct {
		Password string `json:"password"`
	}
	json.Unmarshal(data, &out)

	var body strings.Builder
	body.WriteString(`<div class="alert alert-success">Password reset. Copy it now — it is shown only once.</div>
<div class="settings-view"><div class="settings-section"><h3>New Password</h3>`)
	writeRow(&body, "Password", out.Password)
	body.WriteString(`</div><div class="settings-section"><a href="/modules/mailhost/admin/accounts/` + esc(id) + `" class="btn btn-primary" style="text-decoration:none">Done</a></div></div>`)
	m.writePage(w, r, "Admin", "admin", body.String())
}

func (m *Module) handleAdminDeleteAccount(w http.ResponseWriter, r *http.Request) {
	if !m.requireAdminUI(w, r) {
		return
	}
	id := r.PathValue("id")
	resp, err := m.adminRequest(r, "DELETE", "/admin/accounts/"+id, nil)
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	redirectTo(w, r, "/modules/mailhost/admin?notice="+urlq("account deleted"))
}

func (m *Module) handleAdminLoginToken(w http.ResponseWriter, r *http.Request) {
	if !m.requireAdminUI(w, r) {
		return
	}
	id := r.PathValue("id")
	resp, err := m.adminRequest(r, "POST", "/admin/accounts/"+id+"/login-token", nil)
	if err != nil {
		redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id+"?err="+urlq("request failed"))
		return
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id+"?err="+urlq(apiError(data, resp.StatusCode)))
		return
	}
	var out struct {
		URL       string `json:"url"`
		ExpiresAt string `json:"expiresAt"`
	}
	json.Unmarshal(data, &out)

	var body strings.Builder
	body.WriteString(`<div class="alert alert-success">One-time login link generated. It expires shortly and can be used once.</div>
<div class="settings-view"><div class="settings-section"><h3>Login Link</h3>`)
	writeRow(&body, "URL", out.URL)
	writeRow(&body, "Expires", out.ExpiresAt)
	body.WriteString(`</div><div class="settings-section"><a href="/modules/mailhost/admin/accounts/` + esc(id) + `" class="btn btn-primary" style="text-decoration:none">Done</a></div></div>`)
	m.writePage(w, r, "Admin", "admin", body.String())
}

func (m *Module) handleAdminAddAccountAlias(w http.ResponseWriter, r *http.Request) {
	if !m.requireAdminUI(w, r) {
		return
	}
	id := r.PathValue("id")
	acct, err := m.getAccountByID(r, id)
	if err != nil {
		redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id+"?err="+urlq(err.Error()))
		return
	}
	address := strings.TrimSpace(r.FormValue("address"))
	if address == "" {
		redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id)
		return
	}
	payload, _ := json.Marshal(map[string]string{"address": address})
	resp, err := m.adminRequestAs(acct.Address, "POST", "/admin/aliases", strings.NewReader(string(payload)))
	if err != nil {
		redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id+"?err="+urlq("request failed"))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id+"?err="+urlq(apiError(b, resp.StatusCode)))
		return
	}
	redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id+"?notice="+urlq("alias added"))
}

func (m *Module) handleAdminDeleteAccountAlias(w http.ResponseWriter, r *http.Request) {
	if !m.requireAdminUI(w, r) {
		return
	}
	id := r.PathValue("id")
	acct, err := m.getAccountByID(r, id)
	if err != nil {
		redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id+"?err="+urlq(err.Error()))
		return
	}
	aliasID := strings.TrimSpace(r.FormValue("alias_id"))
	if aliasID == "" {
		redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id)
		return
	}
	resp, err := m.adminRequestAs(acct.Address, "DELETE", "/admin/aliases/"+aliasID, nil)
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id+"?notice="+urlq("alias removed"))
}

func (m *Module) handleAdminSaveAccountSecurity(w http.ResponseWriter, r *http.Request) {
	if !m.requireAdminUI(w, r) {
		return
	}
	if !m.showSecurity {
		http.NotFound(w, r)
		return
	}
	id := r.PathValue("id")
	acct, err := m.getAccountByID(r, id)
	if err != nil {
		redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id+"?err="+urlq(err.Error()))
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
	resp, err := m.adminRequestAs(acct.Address, "PUT", "/admin/security", strings.NewReader(string(payload)))
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	redirectTo(w, r, "/modules/mailhost/admin/accounts/"+id+"?notice="+urlq("security updated"))
}

// --- Domains ---

func (m *Module) renderDomains(w http.ResponseWriter, r *http.Request, notice, errMsg string) {
	csrf := m.api.CSRFToken(r)
	domains := m.fetchDomains(r)

	var body strings.Builder
	if notice != "" {
		body.WriteString(`<div class="alert alert-success">` + esc(notice) + `</div>`)
	}
	if errMsg != "" {
		body.WriteString(`<div class="alert alert-error">` + esc(errMsg) + `</div>`)
	}

	body.WriteString(`<div class="settings-view">
<div class="settings-section"><h3>Add Domain</h3>
<form method="POST" action="/modules/mailhost/admin/domains" style="display:flex;gap:0.5rem;align-items:flex-end">
  <input type="hidden" name="_csrf" value="` + esc(csrf) + `">
  <div class="form-field" style="flex:1;margin-bottom:0">
    <label>Domain</label>
    <input type="text" name="domain" placeholder="example.com" required>
  </div>
  <button type="submit" class="btn btn-primary">Add</button>
</form>
<p style="font-size:var(--text-xs);color:var(--text-tertiary);margin:0.5rem 0 0 0">Added as a trusted domain — immediately live. Publish the shown DNS records for correct deliverability.</p>
</div>`)

	body.WriteString(`<div class="settings-section"><h3>Domains</h3>`)
	if len(domains) == 0 {
		body.WriteString(`<p style="color:var(--text-tertiary);font-size:var(--text-sm)">No domains configured.</p>`)
	} else {
		for _, d := range domains {
			body.WriteString(`<div class="settings-row"><span class="settings-label">` + esc(d.Domain) +
				` <span style="color:var(--text-tertiary);font-size:var(--text-xs)">(` + esc(d.Type) + `, ` + esc(d.Status) + `)</span></span>
<span style="display:flex;gap:0.4rem">
<form method="POST" action="/modules/mailhost/admin/domains/` + esc(d.Domain) + `/check" style="margin:0">
  <input type="hidden" name="_csrf" value="` + esc(csrf) + `">
  <button type="submit" class="btn btn-ghost">Check DNS</button>
</form>
<form method="POST" action="/modules/mailhost/admin/domains/` + esc(d.Domain) + `/delete" style="margin:0">
  <input type="hidden" name="_csrf" value="` + esc(csrf) + `">
  <button type="submit" class="btn btn-ghost btn-danger" onclick="return confirm('Delete this domain?')">Delete</button>
</form>
</span></div>`)
		}
	}
	body.WriteString(`</div></div>`)
	m.writePage(w, r, "Domains", "admin", body.String())
}

func (m *Module) handleAdminDomains(w http.ResponseWriter, r *http.Request) {
	if !m.requireAdminUI(w, r) {
		return
	}
	m.renderDomains(w, r, r.URL.Query().Get("notice"), r.URL.Query().Get("err"))
}

func (m *Module) handleAdminAddDomain(w http.ResponseWriter, r *http.Request) {
	if !m.requireAdminUI(w, r) {
		return
	}
	domain := strings.ToLower(strings.TrimSpace(r.FormValue("domain")))
	if domain == "" {
		m.renderDomains(w, r, "", "domain is required")
		return
	}
	payload, _ := json.Marshal(map[string]string{"domain": domain})
	resp, err := m.adminRequest(r, "POST", "/admin/domains", strings.NewReader(string(payload)))
	if err != nil {
		m.renderDomains(w, r, "", "request failed")
		return
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusCreated {
		m.renderDomains(w, r, "", apiError(data, resp.StatusCode))
		return
	}

	var out struct {
		Domain          string            `json:"domain"`
		RequiredRecords map[string]string `json:"requiredRecords"`
	}
	json.Unmarshal(data, &out)

	var body strings.Builder
	body.WriteString(`<div class="alert alert-success">Domain ` + esc(out.Domain) + ` added and live. Publish these DNS records for deliverability.</div>
<div class="settings-view"><div class="settings-section"><h3>DNS Records</h3>`)
	rec := out.RequiredRecords
	if v, ok := rec["mx"]; ok {
		writeRow(&body, out.Domain, v)
	}
	if v, ok := rec["spf"]; ok {
		writeRow(&body, out.Domain, v)
	}
	if host, ok := rec["dkimHost"]; ok {
		writeRow(&body, host, rec["dkim"])
	}
	if v, ok := rec["dmarc"]; ok {
		writeRow(&body, "_dmarc."+out.Domain, v)
	}
	body.WriteString(`</div><div class="settings-section"><a href="/modules/mailhost/admin/domains" class="btn btn-primary" style="text-decoration:none">Done</a></div></div>`)
	m.writePage(w, r, "Domains", "admin", body.String())
}

func (m *Module) handleAdminCheckDomain(w http.ResponseWriter, r *http.Request) {
	if !m.requireAdminUI(w, r) {
		return
	}
	domain := strings.ToLower(strings.TrimSpace(r.PathValue("domain")))
	resp, err := m.adminRequest(r, "POST", "/admin/domains/"+domain+"/check", nil)
	if err != nil {
		m.renderDomains(w, r, "", "request failed")
		return
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		m.renderDomains(w, r, "", apiError(data, resp.StatusCode))
		return
	}
	var out struct {
		DNSStatus map[string]bool `json:"dnsStatus"`
	}
	json.Unmarshal(data, &out)

	var parts []string
	for _, k := range []string{"mx", "spf", "dkim", "dmarc"} {
		mark := "missing"
		if out.DNSStatus[k] {
			mark = "ok"
		}
		parts = append(parts, strings.ToUpper(k)+": "+mark)
	}
	m.renderDomains(w, r, domain+" — "+strings.Join(parts, ", "), "")
}

func (m *Module) handleAdminDeleteDomain(w http.ResponseWriter, r *http.Request) {
	if !m.requireAdminUI(w, r) {
		return
	}
	domain := strings.ToLower(strings.TrimSpace(r.PathValue("domain")))
	resp, err := m.adminRequest(r, "DELETE", "/admin/domains/"+domain, nil)
	if err != nil {
		m.renderDomains(w, r, "", "request failed")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		m.renderDomains(w, r, "", apiError(b, resp.StatusCode))
		return
	}
	redirectTo(w, r, "/modules/mailhost/admin/domains?notice="+urlq("domain deleted"))
}
