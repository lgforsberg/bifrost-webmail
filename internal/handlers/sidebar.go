package handlers

import (
	"fmt"
	"net/http"
	"strings"
)

var standardFolders = map[string]bool{
	"INBOX":   true,
	"Drafts":  true,
	"Sent":    true,
	"Archive": true,
	"Trash":   true,
	"Junk":    true,
	"Spam":    true,
}

var specialAttributes = map[string]bool{
	"\\Inbox":   true,
	"\\Sent":    true,
	"\\Drafts":  true,
	"\\Trash":   true,
	"\\Junk":    true,
	"\\Archive": true,
}

func isStandardFolder(name string, attrs []string) bool {
	if standardFolders[name] {
		return true
	}
	for _, a := range attrs {
		if specialAttributes[a] {
			return true
		}
	}
	return false
}

func (h *Handlers) SidebarFolders(w http.ResponseWriter, r *http.Request) {
	sess := sessionFromContext(r.Context())
	if sess == nil || len(sess.Accounts) == 0 {
		w.WriteHeader(http.StatusOK)
		return
	}

	acct := &sess.Accounts[sess.ActiveIdx]
	client, err := h.imapClient(r.Context(), acct)
	if err != nil {
		h.logger.Error("sidebar folders connect", "err", err)
		w.WriteHeader(http.StatusOK)
		return
	}
	defer client.Close()

	folders, err := client.ListFolders(r.Context())
	if err != nil {
		h.logger.Error("sidebar folders list", "err", err)
		w.WriteHeader(http.StatusOK)
		return
	}

	csrf := ""
	if sess != nil {
		csrf = sess.CSRFToken
	}

	var html strings.Builder
	for _, f := range folders {
		if isStandardFolder(f.Name, f.Attributes) {
			continue
		}
		hasNoselect := false
		for _, a := range f.Attributes {
			if a == "\\Noselect" {
				hasNoselect = true
				break
			}
		}
		if hasNoselect {
			continue
		}

		escapedName := strings.ReplaceAll(f.Name, `"`, `&quot;`)
		escapedName2 := strings.ReplaceAll(f.Name, `'`, `&#39;`)

		html.WriteString(fmt.Sprintf(`<div class="folder-item" x-data="{ menu: false }">
  <a href="/folder/%s" class="nav-item nav-item-sm">
    <span class="nav-icon nav-icon-sm"><svg viewBox="0 0 24 24"><path d="M22 19a2 2 0 01-2 2H4a2 2 0 01-2-2V5a2 2 0 012-2h5l2 3h9a2 2 0 012 2z"/></svg></span>
    <span class="nav-label">%s</span>
  </a>
  <button class="folder-menu-btn" @click.stop="menu = !menu" title="Folder actions">
    <svg viewBox="0 0 24 24" width="14" height="14"><circle cx="12" cy="5" r="1"/><circle cx="12" cy="12" r="1"/><circle cx="12" cy="19" r="1"/></svg>
  </button>
  <div class="folder-menu" x-show="menu" @click.outside="menu = false" x-cloak>
    <button class="folder-menu-action" @click="menu=false;let n=prompt('Rename folder:','%s');if(n){fetch('/folders/%s/rename',{method:'POST',headers:{'Content-Type':'application/x-www-form-urlencoded'},body:'_csrf=%s&name='+encodeURIComponent(n)}).then(()=>htmx.trigger(document.body,'folderChanged'))}">Rename</button>
    <button class="folder-menu-action folder-menu-danger" @click="menu=false;if(confirm('Delete folder \u201c%s\u201d?')){fetch('/folders/%s/delete',{method:'POST',headers:{'Content-Type':'application/x-www-form-urlencoded'},body:'_csrf=%s'}).then(()=>htmx.trigger(document.body,'folderChanged'))}">Delete</button>
  </div>
</div>`, f.Name, f.Name, escapedName2, f.Name, csrf, escapedName, f.Name, csrf))
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(html.String()))
}
