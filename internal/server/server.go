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
	"github.com/lgforsberg/bifrost-webmail/internal/handlers"
	"github.com/lgforsberg/bifrost-webmail/internal/module"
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
	modules    *module.Registry
	templateFS embed.FS
	staticFS   embed.FS
}

func New(cfg *config.Config, store *session.Store, logger *slog.Logger, templateFS, staticFS embed.FS) *Server {
	a := auth.New(store, cfg.LoginRateLimit, logger)

	s := &Server{
		cfg:        cfg,
		store:      store,
		auth:       a,
		logger:     logger,
		modules:    module.NewRegistry(),
		templateFS: templateFS,
		staticFS:   staticFS,
	}

	var err error
	if s.assets, err = newAssets(staticFS); err != nil {
		panic("fingerprinting static assets: " + err.Error())
	}
	s.loadTemplates()
	s.modules.SetAPI(s)
	return s
}

// ModuleAPI implementation — allows modules to query session data.

func (s *Server) CurrentAccountEmail(r *http.Request) string {
	sess := session.FromContext(r.Context())
	if sess == nil {
		return ""
	}
	return sess.Accounts[sess.ActiveIdx].Email
}

func (s *Server) IsMailHostAccount(r *http.Request) bool {
	sess := session.FromContext(r.Context())
	if sess == nil {
		return false
	}
	return sess.Accounts[sess.ActiveIdx].IsMailHost
}

func (s *Server) CSRFToken(r *http.Request) string {
	sess := session.FromContext(r.Context())
	if sess == nil {
		return ""
	}
	return sess.CSRFToken
}

func (s *Server) Modules() *module.Registry {
	return s.modules
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Static assets
	mux.Handle("GET /static/", http.StripPrefix("/static/", s.assets))

	// Auth routes (no session required)
	h := handlers.New(s.cfg, s.store, s.auth, s.pages, s.modules, s.logger)

	mux.HandleFunc("GET /login", h.LoginPage)
	mux.HandleFunc("POST /login", h.LoginSubmit)
	mux.HandleFunc("POST /logout", h.Logout)
	mux.HandleFunc("GET /auth/token/{token}", h.TokenLogin)

	// App routes (session required)
	mux.HandleFunc("GET /{$}", s.requireAuth(h.Inbox))
	mux.HandleFunc("GET /inbox", s.requireAuth(h.Inbox))
	mux.HandleFunc("GET /folder/{folder}", s.requireAuth(h.FolderView))
	mux.HandleFunc("GET /message/{folder}/{uid}", s.requireAuth(h.MessageView))
	mux.HandleFunc("GET /compose", s.requireAuth(h.ComposeForm))
	mux.HandleFunc("POST /compose/send", s.requireAuth(s.requireCSRF(h.ComposeSend)))
	mux.HandleFunc("POST /compose/draft", s.requireAuth(s.requireCSRF(h.ComposeDraft)))
	mux.HandleFunc("GET /search", s.requireAuth(h.Search))
	// Folders by what they are for, whatever the server calls them.
	for _, role := range []string{"drafts", "sent", "archive", "trash", "junk"} {
		mux.HandleFunc("GET /"+role, s.requireAuth(h.RoleView(role)))
	}
	mux.HandleFunc("GET /approvals", s.requireAuth(h.Approvals))
	mux.HandleFunc("POST /approvals/approve", s.requireAuth(s.requireCSRF(h.ApproveMessage)))
	mux.HandleFunc("POST /approvals/reject", s.requireAuth(s.requireCSRF(h.RejectMessage)))

	// Account management
	mux.HandleFunc("GET /accounts/add", s.requireAuth(h.AddAccountPage))
	mux.HandleFunc("POST /accounts/add", s.requireAuth(s.requireCSRF(h.AddAccountSubmit)))
	mux.HandleFunc("POST /accounts/switch/{idx}", s.requireAuth(s.requireCSRF(h.SwitchAccount)))
	mux.HandleFunc("POST /accounts/remove/{idx}", s.requireAuth(s.requireCSRF(h.RemoveAccount)))

	// Message actions
	mux.HandleFunc("POST /message/{folder}/{uid}/read", s.requireAuth(s.requireCSRF(h.MarkRead)))
	mux.HandleFunc("POST /message/{folder}/{uid}/unread", s.requireAuth(s.requireCSRF(h.MarkUnread)))
	mux.HandleFunc("POST /message/{folder}/{uid}/delete", s.requireAuth(s.requireCSRF(h.DeleteMessage)))
	mux.HandleFunc("POST /message/{folder}/{uid}/move", s.requireAuth(s.requireCSRF(h.MoveMessage)))
	mux.HandleFunc("POST /message/{folder}/{uid}/archive", s.requireAuth(s.requireCSRF(h.ArchiveMessage)))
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
	mux.HandleFunc("GET /proxy/image", s.requireAuth(h.ImageProxy))

	// Attachment download
	mux.HandleFunc("GET /attachment/{folder}/{uid}/{filename}", s.requireAuth(h.DownloadAttachment))

	// Module routes
	s.modules.RegisterRoutes(mux, s.requireAuth, s.requireCSRF)

	return s.recoverMiddleware(s.requestLog(mux))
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
		"formatDate": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			now := time.Now()
			if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
				return t.Format("15:04")
			}
			if t.Year() == now.Year() {
				return t.Format("Jan 2")
			}
			return t.Format("2 Jan 2006")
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
		sess := s.auth.SessionFromRequest(r)
		if sess == nil {
			if isHTMXRequest(r) {
				w.Header().Set("HX-Redirect", "/login")
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		ctx := withSession(r.Context(), sess)
		next(w, r.WithContext(ctx))
	}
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
				s.logger.Error("panic recovered", "panic", rec, "path", r.URL.Path)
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
		s.logger.Debug("request", "method", r.Method, "path", r.URL.Path)
		next.ServeHTTP(w, r)
	})
}

func isHTMXRequest(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true"
}
