package handlers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"

	"github.com/lgforsberg/bifrost-webmail/internal/auth"
	"github.com/lgforsberg/bifrost-webmail/internal/config"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
	maillib "github.com/lgforsberg/bifrost/mail"
)

type Handlers struct {
	cfg    *config.Config
	store  *session.Store
	auth   *auth.Auth
	pages  map[string]*template.Template
	logger *slog.Logger
	// live shares the mail server's answers between an account's streams.
	live *liveCounts
}

func New(cfg *config.Config, store *session.Store, a *auth.Auth, pages map[string]*template.Template, logger *slog.Logger) *Handlers {
	return &Handlers{
		cfg:    cfg,
		store:  store,
		auth:   a,
		pages:  pages,
		logger: logger,
		live:   newLiveCounts(),
	}
}

// pageData is the common data passed to all page templates.
type pageData struct {
	Session   *session.Session
	Account   *session.AccountSession
	Title     string
	ActiveNav string
	CSRFToken string
	Content   any
	IsHTMX    bool
}

func (h *Handlers) page(r *http.Request, title, activeNav string, content any) pageData {
	sess := sessionFromContext(r.Context())
	var acct *session.AccountSession
	if sess != nil && len(sess.Accounts) > 0 {
		idx := sess.ActiveIdx
		if idx >= len(sess.Accounts) {
			idx = 0
		}
		acct = &sess.Accounts[idx]
	}

	csrf := ""
	if sess != nil {
		csrf = sess.CSRFToken
	}

	return pageData{
		Session:   sess,
		Account:   acct,
		Title:     title,
		ActiveNav: activeNav,
		CSRFToken: csrf,
		Content:   content,
		IsHTMX:    r.Header.Get("HX-Request") == "true",
	}
}

// render writes a full page, or just its "page-content" block for an htmx
// request, which swaps it into #main-content.
func (h *Handlers) render(w http.ResponseWriter, r *http.Request, tmpl string, data pageData) {
	if data.IsHTMX {
		h.renderBlocks(w, tmpl, data, "htmx-title", "page-content")
		return
	}
	h.renderBlocks(w, tmpl, data, "base.html")
}

// renderBlocks writes the named blocks of a page template, in order. An htmx
// fragment that amounts to navigation should lead with "htmx-title": htmx
// lifts that <title> into document.title, so the tab title keeps up.
func (h *Handlers) renderBlocks(w http.ResponseWriter, tmpl string, data pageData, blocks ...string) {
	t, ok := h.pages[tmpl]
	if !ok {
		h.logger.Error("template not found", "template", tmpl)
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}

	// Buffer so a failing block yields a clean 500, not half a page.
	var buf bytes.Buffer
	for _, b := range blocks {
		if err := t.ExecuteTemplate(&buf, b, data); err != nil {
			h.logger.Error("template render", "template", tmpl, "block", b, "err", err)
			http.Error(w, "render error", http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}

// renderBlock writes one template from templates/partials, which every page
// template carries, with data of its own.
func (h *Handlers) renderBlock(w http.ResponseWriter, block string, data any) {
	t, ok := h.pages["mail.html"]
	if !ok {
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, block, data); err != nil {
		h.logger.Error("block render", "block", block, "err", err)
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	buf.WriteTo(w)
}

func (h *Handlers) renderPartial(w http.ResponseWriter, tmpl string, data any) {
	t, ok := h.pages[tmpl]
	if !ok {
		h.logger.Error("partial template not found", "template", tmpl)
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(w, "page-content", data); err != nil {
		h.logger.Error("partial render", "template", tmpl, "err", err)
		http.Error(w, "render error", http.StatusInternalServerError)
	}
}

// imapClient creates a connected IMAP client for the active account.
func (h *Handlers) imapClient(ctx context.Context, acct *session.AccountSession) (*maillib.IMAPClient, error) {
	cfg := maillib.AccountConfig{
		Address:        acct.Email,
		DisplayName:    acct.DisplayName,
		IMAPHost:       acct.IMAPHost,
		IMAPPort:       acct.IMAPPort,
		IMAPEncryption: acct.IMAPEncrypt,
		SMTPHost:       acct.SMTPHost,
		SMTPPort:       acct.SMTPPort,
		SMTPEncryption: acct.SMTPEncrypt,
		Username:       acct.Username,
		Password:       acct.Password,
	}

	client := maillib.NewIMAPClient(cfg, h.logger)
	if err := client.Connect(ctx); err != nil {
		return nil, err
	}
	return client, nil
}

// MaxWholeMessage is the largest message that is opened: read, answered,
// forwarded, or searched for an attachment. Opening one means holding all
// of it in memory, attachments included, so the mail server is asked how
// large it is first. The limit is well above what Compose can send
// (MaxComposeBytes, larger once encoded), so that whatever was written here
// can be opened here. A variable so that tests need no 50 MB message.
var MaxWholeMessage int64 = 50 << 20

// tooLargeError says a message was not opened because of its size.
type tooLargeError struct{ size int64 }

func (e *tooLargeError) Error() string {
	return fmt.Sprintf("the message is %s, and at most %s can be opened here", sizeLabel(e.size), sizeLabel(MaxWholeMessage))
}

// tooLarge is what the person is told about a message that is not opened
// for its size, or "" when err is something else.
func tooLarge(err error) string {
	var e *tooLargeError
	if !errors.As(err, &e) {
		return ""
	}
	return fmt.Sprintf("This message is %s, which is more than can be opened here (%s). Another mail program can open it.", sizeLabel(e.size), sizeLabel(MaxWholeMessage))
}

// fetchMessage is FetchMessage for a message of reasonable size, and an
// error that says so for one that is not.
func fetchMessage(ctx context.Context, client *maillib.IMAPClient, folder string, uid uint32, peek bool) (*maillib.Message, error) {
	size, err := client.MessageSize(ctx, folder, uid)
	if err != nil {
		return nil, err
	}
	if size > MaxWholeMessage {
		return nil, &tooLargeError{size: size}
	}
	return client.FetchMessage(ctx, folder, uid, peek)
}

// accountConfig returns a mail-library AccountConfig for the active account.
func (h *Handlers) accountConfig(acct *session.AccountSession) maillib.AccountConfig {
	return maillib.AccountConfig{
		Address:        acct.Email,
		DisplayName:    acct.DisplayName,
		IMAPHost:       acct.IMAPHost,
		IMAPPort:       acct.IMAPPort,
		IMAPEncryption: acct.IMAPEncrypt,
		SMTPHost:       acct.SMTPHost,
		SMTPPort:       acct.SMTPPort,
		SMTPEncryption: acct.SMTPEncrypt,
		Username:       acct.Username,
		Password:       acct.Password,
	}
}
