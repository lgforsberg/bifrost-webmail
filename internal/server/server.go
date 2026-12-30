package server

import (
	"embed"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lgforsberg/bifrost-webmail/internal/auth"
	"github.com/lgforsberg/bifrost-webmail/internal/config"
	"github.com/lgforsberg/bifrost-webmail/internal/discover"
	"github.com/lgforsberg/bifrost-webmail/internal/handlers"
	"github.com/lgforsberg/bifrost-webmail/internal/sanitize"
	"github.com/lgforsberg/bifrost-webmail/internal/session"
)

type Server struct {
	cfg        *config.Config
	store      *session.Store
	auth       *auth.Auth
	logger     *slog.Logger
	pages      map[string]*template.Template
	assets     *assets
	templateFS embed.FS
	staticFS   embed.FS
	// whole holds a slot for each request that loads a whole message.
	whole chan struct{}
}

// maxWholeMessages is how many requests may hold a whole message in memory
// at one time. Opening a message, downloading an attachment, answering,
// sending and approving all fetch the message with its attachments, and
// nothing else bounds how many of those can be in flight. The rest wait
// their turn.
const maxWholeMessages = 6

// wholeWait is how long a request waits for its turn before saying so.
var wholeWait = 20 * time.Second

// wholeMessage lets a handler that loads whole messages run when there is
// room for it.
func (s *Server) wholeMessage(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		wait := time.NewTimer(wholeWait)
		defer wait.Stop()
		select {
		case s.whole <- struct{}{}:
			defer func() { <-s.whole }()
			next(w, r)
		case <-r.Context().Done():
		case <-wait.C:
			w.Header().Set("Retry-After", "10")
			http.Error(w, "The webmail is busy with large messages right now. Please try again in a moment.", http.StatusServiceUnavailable)
		}
	}
}

func New(cfg *config.Config, store *session.Store, logger *slog.Logger, templateFS, staticFS embed.FS) *Server {
	m := cfg.Mail
	policy := discover.New(discover.ServerConfig{
		IMAPHost: m.IMAPHost, IMAPPort: m.IMAPPort, IMAPEncrypt: m.IMAPEncryption,
		SMTPHost: m.SMTPHost, SMTPPort: m.SMTPPort, SMTPEncrypt: m.SMTPEncryption,
	}, m.Domains, m.AllowOtherServers)
	a := auth.New(store, policy, cfg.LoginRateLimit, logger)

	s := &Server{
		cfg:        cfg,
		store:      store,
		auth:       a,
		logger:     logger,
		templateFS: templateFS,
		staticFS:   staticFS,
		whole:      make(chan struct{}, maxWholeMessages),
	}

	var err error
	if s.assets, err = newAssets(staticFS); err != nil {
		panic("fingerprinting static assets: " + err.Error())
	}
	s.loadTemplates()
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Static assets
	mux.Handle("GET /static/", http.StripPrefix("/static/", s.assets))

	// Auth routes (no session required)
	h := handlers.New(s.cfg, s.store, s.auth, s.pages, s.logger)

	// Signing in and out have no session to carry a CSRF token, so they
	// take requests from this site's own pages only.
	mux.HandleFunc("GET /login", h.LoginPage)
	mux.HandleFunc("POST /login", s.sameOrigin(h.LoginSubmit))
	mux.HandleFunc("POST /logout", s.sameOrigin(h.Logout))

	// App routes (session required)
	mux.HandleFunc("GET /{$}", s.requireAuth(h.Inbox))
	mux.HandleFunc("GET /inbox", s.requireAuth(h.Inbox))
	mux.HandleFunc("GET /folder/{folder}", s.requireAuth(h.FolderView))
	mux.HandleFunc("GET /message/{folder}/{uid}", s.requireAuth(s.wholeMessage(h.MessageView)))
	mux.HandleFunc("GET /compose", s.requireAuth(s.wholeMessage(h.ComposeForm)))
	mux.HandleFunc("POST /compose/send", s.requireAuth(s.requireCSRF(s.wholeMessage(h.ComposeSend))))
	mux.HandleFunc("POST /compose/draft", s.requireAuth(s.requireCSRF(s.wholeMessage(h.ComposeDraft))))
	mux.HandleFunc("GET /search", s.requireAuth(h.Search))
	// Folders by what they are for, whatever the server calls them.
	for _, role := range []string{"drafts", "sent", "archive", "trash", "junk"} {
		mux.HandleFunc("GET /"+role, s.requireAuth(h.RoleView(role)))
	}
	mux.HandleFunc("GET /approvals", s.requireAuth(s.wholeMessage(h.Approvals)))
	mux.HandleFunc("POST /approvals/approve", s.requireAuth(s.requireCSRF(s.wholeMessage(h.ApproveMessage))))
	mux.HandleFunc("POST /approvals/reject", s.requireAuth(s.requireCSRF(s.wholeMessage(h.RejectMessage))))

	// Account management
	mux.HandleFunc("GET /accounts/add", s.requireAuth(h.AddAccountPage))
	mux.HandleFunc("POST /accounts/add", s.requireAuth(s.requireCSRF(h.AddAccountSubmit)))
	mux.HandleFunc("POST /accounts/switch/{idx}", s.requireAuth(s.requireCSRF(h.SwitchAccount)))
	mux.HandleFunc("POST /accounts/remove/{idx}", s.requireAuth(s.requireCSRF(h.RemoveAccount)))

	// Message actions
	mux.HandleFunc("POST /message/{folder}/{uid}/read", s.requireAuth(s.requireCSRF(h.MarkRead)))
	mux.HandleFunc("POST /message/{folder}/{uid}/unread", s.requireAuth(s.requireCSRF(h.MarkUnread)))
	mux.HandleFunc("POST /messages/move", s.requireAuth(s.requireCSRF(h.MoveMessages)))

	// Folder management
	mux.HandleFunc("GET /sidebar/folders", s.requireAuth(h.SidebarFolders))
	mux.HandleFunc("POST /folders/create", s.requireAuth(s.requireCSRF(h.CreateFolder)))
	mux.HandleFunc("POST /folders/{folder}/rename", s.requireAuth(s.requireCSRF(h.RenameFolder)))
	mux.HandleFunc("POST /folders/{folder}/delete", s.requireAuth(s.requireCSRF(h.DeleteFolder)))

	// Settings
	mux.HandleFunc("GET /settings", s.requireAuth(h.Settings))
	mux.HandleFunc("POST /settings", s.requireAuth(s.requireCSRF(h.SaveSettings)))

	// SSE events
	mux.HandleFunc("GET /events", s.requireAuth(h.Events))

	// Image proxy for HTML emails
	mux.HandleFunc("GET /proxy/image/{sig}", s.requireAuth(h.ImageProxy))

	// Attachment download
	// By position in the message; the trailing name is for the browser.
	mux.HandleFunc("GET /attachment/{folder}/{uid}/{index}/{filename}", s.requireAuth(s.wholeMessage(h.DownloadAttachment)))
	mux.HandleFunc("GET /attachment/{folder}/{uid}/{index}", s.requireAuth(s.wholeMessage(h.DownloadAttachment)))

	return s.recoverMiddleware(s.securityHeaders(s.requestLog(limitBody(mux))))
}

func (s *Server) loadTemplates() {
	funcMap := template.FuncMap{
		"asset": s.assets.assetURL,
		// folderURL escapes a folder name as a single path segment, so a
		// subfolder such as "Family/Photos" keeps working in a URL.
		"folderURL": url.PathEscape,
		"plainText": func(text string) template.HTML {
			return template.HTML(sanitize.LinkifyText(text))
		},
		"hasFlag": func(flags []string, flag string) bool {
			for _, f := range flags {
				if strings.EqualFold(f, flag) {
					return true
				}
			}
			return false
		},
		"isUnread": func(flags []string) bool {
			for _, f := range flags {
				if strings.EqualFold(f, "\\Seen") {
					return false
				}
			}
			return true
		},
		"activeClass": func(current, target string) string {
			if current == target {
				return "active"
			}
			return ""
		},
		"truncate": func(s string, n int) string {
			if len(s) <= n {
				return s
			}
			return s[:n] + "…"
		},
		"add": func(a, b int) int {
			return a + b
		},
		// A time as the instant it is, and as text for a browser that
		// runs no script; static/js/times.js rewrites it in the reader's
		// own time zone.
		"isoTime": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			return t.UTC().Format(time.RFC3339)
		},
		"fullDate": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			return t.UTC().Format("2 Jan 2006 15:04 UTC")
		},
	}

	tmplFS, _ := fs.Sub(s.templateFS, "templates")

	// Parse base layout + partials as a reusable skeleton.
	base := template.Must(
		template.New("base").Funcs(funcMap).ParseFS(tmplFS,
			"layouts/*.html",
			"partials/*.html",
		),
	)

	// Build a per-page template map: clone the base and parse each page
	// template into its own copy so that {{define "page-content"}} doesn't
	// collide across pages.
	pageFiles, _ := fs.Glob(tmplFS, "pages/*.html")
	s.pages = make(map[string]*template.Template, len(pageFiles))
	for _, pf := range pageFiles {
		name := strings.TrimPrefix(pf, "pages/")
		clone := template.Must(base.Clone())
		template.Must(clone.ParseFS(tmplFS, pf))
		s.pages[name] = clone
	}
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, err := s.auth.SessionFromRequest(r)
		if err != nil {
			// The session store failed. That is not the same as being
			// signed out: sending the person to the login page would lose
			// what they were doing, a message being sent for one.
			s.logger.Error("reading session", "err", err)
			w.Header().Set("Retry-After", "2")
			http.Error(w, "The webmail is busy. Try again in a moment.", http.StatusServiceUnavailable)
			return
		}
		if sess == nil {
			if isHTMXRequest(r) {
				w.Header().Set("HX-Redirect", "/login")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		// Mail is private to the person signed in. Nothing behind the
		// login is kept by the browser or anything between it and us, so
		// signing out leaves nothing to find. A handler that wants caching
		// (the image proxy) sets its own header.
		w.Header().Set("Cache-Control", "no-store")
		ctx := withSession(r.Context(), sess)
		next(w, r.WithContext(ctx))
	}
}

// sameOrigin refuses a request that another site's page made.
func (s *Server) sameOrigin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !auth.SameOrigin(r) {
			http.Error(w, "This request did not come from the webmail's own pages.", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// contentSecurityPolicy is what a page of the webmail may load and run.
// Inline script and eval are there for Alpine and the small inline scripts
// in the layout. A message's HTML is shown in a sandboxed frame that
// inherits this policy and adds a stricter one of its own (see
// handlers.messageFrame).
const contentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self' 'unsafe-inline' 'unsafe-eval'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"font-src 'self' data:; " +
	"img-src 'self' data: blob:; " +
	"frame-src 'self'; connect-src 'self'; object-src 'none'; " +
	"base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

// securityHeaders sets the browser-side protections on every response, so
// they hold whatever is, or is not, in front of the application. A handler
// may replace them; the image proxy does.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}

// maxFormBytes is the most any request may send, Compose aside: every other
// form is a handful of short fields.
const maxFormBytes = 1 << 20

// limitBody caps what a request may send before anything reads it. The CSRF
// check reads the form to find its token, and would otherwise take in a
// body of any size on the way; Compose, which carries attachments, gets the
// room it needs and nothing else does.
func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Body != http.NoBody {
			limit := int64(maxFormBytes)
			if r.URL.Path == "/compose/send" || r.URL.Path == "/compose/draft" {
				limit = handlers.MaxComposeBytes
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireCSRF(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess := SessionFromContext(r.Context())
		if sess == nil || !s.auth.ValidateCSRF(r, sess) {
			http.Error(w, "invalid CSRF token", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func (s *Server) recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.logger.Error("panic recovered", "panic", rec, "route", route(r))
				http.Error(w, "internal error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/static/") || r.URL.Path == "/events" {
			next.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
		s.logger.Debug("request", "route", route(r))
	})
}

// route names a request for the log by the pattern it matched, such as
// "GET /message/{folder}/{uid}", and never by its path: paths carry folder
// names, and a log is read by more people than a mailbox is.
func route(r *http.Request) string {
	if r.Pattern != "" {
		return r.Pattern
	}
	return r.Method + " (no route)"
}

func isHTMXRequest(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true"
}
