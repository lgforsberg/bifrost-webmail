package module

import (
	"net/http"
)

// Module is the interface that host-specific modules implement.
type Module interface {
	// ID returns a unique identifier (e.g., "mailhost").
	ID() string

	// Name returns a human-readable name for the nav.
	Name() string

	// IsAvailable probes whether this module's backing service is reachable.
	IsAvailable() bool

	// Init is called after registration, providing the module with core webmail APIs.
	Init(api ModuleAPI)

	// Routes returns HTTP route patterns and their handlers.
	// Patterns should be prefixed with /modules/{id}/.
	Routes() []Route

	// NavItems returns items to show in the sidebar navigation.
	NavItems() []NavItem

	// SettingsPanels returns settings panel partials this module provides.
	SettingsPanels() []SettingsPanel
}

type Route struct {
	Pattern     string
	Handler     http.HandlerFunc
	RequireCSRF bool
}

type NavItem struct {
	Label string
	Icon  string
	Path  string
	Badge int
}

type SettingsPanel struct {
	Title       string
	TemplateKey string
}

// ModuleAPI exposes core webmail data to modules.
type ModuleAPI interface {
	CurrentAccountEmail(r *http.Request) string
	IsMailHostAccount(r *http.Request) bool
	CSRFToken(r *http.Request) string
}

type Registry struct {
	modules []Module
	api     ModuleAPI
}

func NewRegistry() *Registry {
	return &Registry{}
}

func (r *Registry) Register(m Module) {
	if r.api != nil {
		m.Init(r.api)
	}
	r.modules = append(r.modules, m)
}

func (r *Registry) SetAPI(api ModuleAPI) {
	r.api = api
	for _, m := range r.modules {
		m.Init(api)
	}
}

func (r *Registry) Available() []Module {
	var available []Module
	for _, m := range r.modules {
		if m.IsAvailable() {
			available = append(available, m)
		}
	}
	return available
}

func (r *Registry) All() []Module {
	return r.modules
}

func (r *Registry) Get(id string) Module {
	for _, m := range r.modules {
		if m.ID() == id {
			return m
		}
	}
	return nil
}

func (r *Registry) NavItems() []NavItem {
	var items []NavItem
	for _, m := range r.modules {
		if m.IsAvailable() {
			items = append(items, m.NavItems()...)
		}
	}
	return items
}

// RegisterRoutes adds all module routes to the mux.
func (r *Registry) RegisterRoutes(mux *http.ServeMux, authWrap, csrfWrap func(http.HandlerFunc) http.HandlerFunc) {
	for _, m := range r.modules {
		for _, route := range m.Routes() {
			h := authWrap(route.Handler)
			if route.RequireCSRF {
				h = authWrap(csrfWrap(route.Handler))
			}
			mux.HandleFunc(route.Pattern, h)
		}
	}
}
