# Bifrost Webmail

Standalone Go webmail for end users — fast, calm browser-based access to IMAP/SMTP email accounts, built on [`github.com/lgforsberg/bifrost`](https://github.com/lgforsberg/bifrost).

## Quick Start

```bash
# Development
go run ./cmd/webmail -config config.dev.toml

# Build
go build -o bifrost-webmail ./cmd/webmail

# Build Tiptap editor bundle (one-time)
scripts/bundle-tiptap.sh

# Production
./bifrost-webmail -config /etc/bifrost-webmail/config.toml
```

## Architecture

Single Go binary with embedded templates and static assets. No SPA JavaScript framework — server-rendered HTML with targeted interactivity.

```
cmd/webmail/         — entrypoint
internal/
  server/            — HTTP server, template loading, routes
  handlers/          — page handlers (inbox, message, compose, search, settings)
  session/           — SQLite session store, encrypted credential storage
  sanitize/          — HTML email sanitization, plain-text links
  discover/          — IMAP/SMTP auto-discovery by email domain
modules/
  mailhost/          — Optional Mail Host admin API integration
templates/
  layouts/           — base HTML layout
  partials/          — sidebar, account bar, navigation
  pages/             — mail (list + reader), compose, search, settings, login, approvals
static/
  css/               — Open Props tokens, layout, components, theme, mail view
  js/                — htmx, Alpine.js, htmx SSE extension, Tiptap bundle, pane sync
  img/               — Bifrost logo
deploy/              — systemd unit, Nginx config, production config template
scripts/             — Tiptap bundler
```

### Frontend Stack

| Layer | Technology | Role |
|-------|-----------|------|
| Rendering | Go `html/template` | Server-side HTML — per-page template cloning to avoid `{{define}}` collisions |
| Interactivity | htmx | Partial updates, SSE connection, `HX-Redirect` for account switching and auth |
| Client state | Alpine.js | Compose form, folder management, dropdowns, theme toggle, keyboard shortcuts |
| Design tokens | Open Props | Spacing, sizing, easing, with custom neutral color palette |
| Icons | Lucide | Inline SVG stroke icons for sidebar navigation |
| Rich text | Tiptap | Headless editor, vanilla JS bundle via esbuild (vendored) |

### Features

| Feature | Implementation |
|---------|---------------|
| Reading pane | List and message side by side when the content area is at least 60rem wide (a CSS container query, so the sidebar counts). Narrower, one pane at a time with a back link. Clicking a row swaps only the reader; a direct link to a message renders both panes with the row selected. Drag the divider (or focus it and use the arrow keys) to resize the list; the width is kept per browser, and a double-click resets it. |
| Phones | Below 769px a slim top bar holds a menu button, the account and Compose. The menu opens the whole sidebar as a drawer (folders, Settings, Sign out); the backdrop, the close button, Esc or following a link closes it, and a dot on the menu button means unread mail in the Inbox. |
| Inbox & folders | Pagination ("Load more" appends rows in place), unread counts, htmx partials. Inbox, Drafts, Sent, Archive, Junk and Trash are found by what they are for (RFC 6154 special-use attributes, then conventional names such as Stalwart's "Sent Items", "Deleted Items" and "Junk Mail"), at `/sent`, `/archive`, `/junk`, `/trash`. Every other folder is listed as a tree in the sidebar's Folders section, with create/rename/delete; subfolders such as `Family/Photos` work in URLs. |
| Moving mail | Select rows with their checkbox, Cmd/Ctrl-click or Shift-click, then drag them onto any folder in the sidebar, or use Move to… (also on the open message, and the only way on a phone), Archive or Delete. All of it goes through `POST /messages/move`; moved rows leave the list without a reload, the next message opens if the open one moved, and a toast says where things went. Delete moves to Trash; only deleting in Trash erases, after asking. Archive creates the Archive folder if the account has none. |
| Message view | HTML sanitization + iframe `srcdoc` sandboxed with no scripts and no popups, auto-sizing iframe, attachment download, plain text with clickable links. Links in HTML mail are opened by `static/js/panes.js`: web addresses in a new tab with no opener and no referrer, `mailto:` in Compose, `#` links by scrolling; any other scheme (`javascript:` included, however disguised) does nothing. |
| Remote images | Hidden by default, since loading them tells the sender when (and roughly where) a message was read. A note above the message offers Show images, which reloads it with `?images=1` so its images, backgrounds and CSS `url()`s go through the image proxy. `srcset` is always dropped. |
| Compose | Tiptap rich text (bold, italic, headings, lists, links, tables, code blocks), file attachments, drag-drop, Cc/Bcc toggle |
| Reply/forward | Reply, reply all, forward — quoted content, correct threading headers |
| Search | Server-side IMAP search by sender, subject, body, date, flags |
| Multi-account | Vertical account bar, shown once there are two or more accounts (with one, "Add account" sits in the sidebar footer), per-account independent sessions. Add/remove/switch with full page reload via `HX-Redirect`. IMAP/SMTP auto-discovery. |
| Real-time | SSE with periodic IMAP polling, live unread counts, new mail notifications |
| Approval flow | `$PendingApproval` IMAP keyword, review/approve/reject UI for agent-drafted mail |
| Keyboard shortcuts | `j`/`k` navigate, `Enter` open, `x` select, `Esc` clear selection, `g`+`i`/`d`/`s`/`a`/`j`/`t` go to Inbox/Drafts/Sent/Archive/Junk/Trash, `c` compose, `r` reply, `a` reply all, `f` forward, `e` archive, `v` move, `#` delete (on the selection when there is one, otherwise the open message), `?` all shortcuts |
| Dark/light mode | OS preference as default, manual toggle, `localStorage` persistence, no FOUC |
| Sessions | Per-account independent sessions in SQLite with NaCl secretbox credential encryption |
| Static assets | Embedded in the binary. Templates link them with `{{asset "css/base.css"}}`, which appends a content hash (`?v=…`); hashed URLs are cached for a year, anything else revalidates by ETag. A deploy reaches browsers on the next page load. |
| Security | CSRF tokens per active session, login rate limiting, HTML email sanitization, CSP headers (from the Nginx config). The remote image proxy fetches only from public addresses (checked at connect time, so DNS and redirects can't reach internal services) and passes on images only, never SVG, with `nosniff` and a sandboxing CSP. |

## Configuration

TOML config file. Environment variables override config file values where noted.

```toml
listen_addr = "127.0.0.1:8092"
data_dir = "/var/lib/bifrost-webmail"
debug = false

# 32-byte hex key — omit to auto-generate (sessions won't survive restarts)
session_key = ""
session_idle_timeout_days = 7
session_absolute_timeout_days = 30
login_rate_limit_per_min = 10

[mailhost]
enabled = false
api_addr = "http://127.0.0.1:8091"
admin_key = ""
webmail_url = "https://webmail.example.com"
provider_name = "Bifrost Mail"
admin_emails = []
show_security = false
domains = ["example.com"]
imap_host = "mail.example.com"
smtp_host = "mail.example.com"
```

| Config Key | Env Override | Default | Description |
|-----------|-------------|---------|-------------|
| `listen_addr` | `LISTEN_ADDR` | `127.0.0.1:8092` | Listen address |
| `data_dir` | `DATA_DIR` | `/var/lib/bifrost-webmail` | SQLite data directory |
| `debug` | — | `false` | Debug logging |
| `session_key` | `SESSION_KEY` | (ephemeral) | 64-char hex key (32 bytes) for session encryption |
| `session_idle_timeout_days` | — | `7` | Session idle timeout |
| `session_absolute_timeout_days` | — | `30` | Session absolute timeout |
| `login_rate_limit_per_min` | — | `10` | Max login attempts per IP per minute |
| `mailhost.enabled` | — | `false` | Enable optional Mail Host management module |
| `mailhost.api_addr` | — | `http://127.0.0.1:8091` | Mail Host API address |
| `mailhost.admin_key` | `MAILHOST_ADMIN_KEY` | — | Mail Host admin API key (also enables module) |
| `mailhost.webmail_url` | `WEBMAIL_BASE_URL` | — | Public webmail base URL |
| `mailhost.provider_name` | `MAILHOST_PROVIDER_NAME` | — | Optional provider label shown on Settings page |
| `mailhost.admin_emails` | `MAILHOST_ADMIN_EMAILS` | `[]` | Comma-separated mailboxes granted the admin console |
| `mailhost.show_security` | — | `false` | Show per-account Heimdal security panel |
| `mailhost.domains` | `MAILHOST_DOMAINS` | `[]` | Domains mapped to `imap_host` / `smtp_host` for email+password login |
| `mailhost.imap_host` | `MAILHOST_IMAP_HOST` | — | Default/discovered IMAPS (`993`) host |
| `mailhost.smtp_host` | `MAILHOST_SMTP_HOST` | — | Default/discovered SMTPS (`465`) host |

## License

MIT License — Copyright (c) 2026 Lars Göran Forsberg. See [LICENSE](LICENSE).
