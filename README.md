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
  auth/              — sign-in, sessions per request, rate limit, same-origin and proxy-header checks
  discover/          — which mail server an address signs in to (the sign-in policy)
  netguard/          — "is this address on the public internet", for the image proxy and typed servers
  config/            — TOML config and environment overrides
templates/
  layouts/           — base HTML layout
  partials/          — sidebar, account bar, navigation
  pages/             — mail (list + reader), compose, search, settings, login, approvals
static/
  css/               — Open Props tokens, layout, components, theme, mail view
  js/                — htmx, Alpine.js, Tiptap bundle, and the page scripts
  img/               — Bifrost logo
deploy/              — systemd unit, Nginx config, production config template
scripts/             — Tiptap bundler
```

### Frontend Stack

| Layer | Technology | Role |
|-------|-----------|------|
| Rendering | Go `html/template` | Server-side HTML — per-page template cloning to avoid `{{define}}` collisions |
| Interactivity | htmx | Partial updates, `HX-Redirect` for account switching and auth |
| Client state | Alpine.js | Folder management, dropdowns, theme toggle, keyboard shortcuts |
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
| Message view | A message's HTML is parsed (`golang.org/x/net/html`) and written out again from a list of what is allowed (`internal/sanitize/html.go`): elements that format text, a few attributes, links to the web and to mail addresses, pictures carried in the message, and styles in a reduced form. Scripts, forms, frames, embedded documents, SVG and the rest are not on the list and do not come through, however they are spelled. Pictures that are parts of the message (`cid:`) are shown from those parts, with nothing fetched. The result goes into an iframe `srcdoc` sandboxed with no scripts and no popups, sized to its content; plain text gets clickable links. HTML that would parse into a tree far larger than itself is shown as its text instead. A message is asked for by size before it is opened, and one over 50 MB is not loaded (the page says so). Attachments are downloaded by their position in the message (`/attachment/{folder}/{uid}/{index}/{filename}`), so two files with one name, or a name with odd characters, are still the right file; they are always sent as a download, never shown in the page. Links in HTML mail are opened by `static/js/panes.js`: web addresses in a new tab with no opener and no referrer, `mailto:` in Compose, `#` links by scrolling; any other scheme (`javascript:` included, however disguised) does nothing. |
| Remote images | Hidden by default, since loading them tells the sender when (and roughly where) a message was read. A note above the message offers Show images, which reloads it with `?images=1` so its images, backgrounds and CSS `url()`s go through the image proxy. `srcset` is always dropped. What enforces this is a content security policy inside the message's frame: nothing loads from the network at all (inline styles and `data:` images only) until images are shown, and then only from the image proxy. So fonts, stylesheets and addresses written in ways the rewriting does not recognise stay out too. |
| Compose | Tiptap rich text (bold, italic, headings, lists, links, tables, code blocks) sent as HTML with a plain-text version beside it (quotes as `>`, lists as `-`, link addresses kept). To, Cc and Bcc take the usual address lists (`Name <a@b>`, commas or semicolons); an entry that is not an address is named under its field and nothing is sent. Files are attached by picking or dropping them, up to 25 MB a message, and the list on screen is exactly what goes out. Send and Save draft answer in place: a refusal by the mail server or a failed upload shows why and keeps everything typed. A message that was sent but could not be copied to Sent says so. |
| Drafts | Save draft keeps To, Cc, Bcc, formatting and attachments, and replaces the earlier version instead of adding another. Opening a message in Drafts offers Edit draft (`/compose?draft_uid=…`); sending it removes it from Drafts. A draft is opened, replaced and removed in the server's Drafts folder only, whatever a link or form says, so no other message can be edited "as a draft". Pictures in a draft's text survive editing when they are written into the HTML itself; ones loaded from the web, or referring to an attached part, are taken out of the text, and the page says so (attached parts stay attached). |
| Reply/forward | Reply answers the Reply-To address when there is one; Reply all adds everyone else and leaves your own address out. `In-Reply-To` and `References` continue the thread. The original is quoted as text (also when it came as HTML only), so nothing in it can act inside Compose. Forward lists the original's attachments with a tick each, and the ticked ones go along. |
| Search | Server-side IMAP search by sender, subject, body, date, flags; results newest first by date |
| Times | Shown in the reader's own time zone and language: the page carries each time as an instant (`<time datetime>`), and `static/js/times.js` writes it out. Without script the text is UTC and says so. |
| Sign-in | An installation serves one mail server, named under `[mail]`. The login form asks for an address and a password, and the password is checked against that server and no other; nothing a visitor types chooses where it goes. With `allow_other_servers = true` the webmail also works as a client for other providers: a few large ones are recognised by exact domain or by their mail exchangers, and "Server settings" lets people type a server, which must be a public host on a mail port and is always encrypted. Addresses in `domains` use the configured server regardless. |
| Multi-account | Vertical account bar, shown once there are two or more accounts (with one, "Add account" sits in the sidebar footer), per-account independent sessions. Add/remove/switch with full page reload via `HX-Redirect`. |
| Live updates | The page opens one stream (`GET /events`, `static/js/live.js`) and the unread badge, the approvals badge and the phone's menu dot follow it; new mail is announced. The server asks the mail server every 30 seconds with `STATUS` (numbers, no messages), once per account however many tabs are open, and says something only when a number changed. A session can hold six streams. A stream ends when its session does. |
| Approval flow | Drafts an agent left with the `$PendingApproval` IMAP keyword are listed under Approvals with everything that would go out: the sender the draft names (flagged when it is not the address signed in with), To, Cc, Bcc, attachments, and the message in the version recipients will read, which is the formatted one when there is one, shown in the same kind of sandboxed frame as received mail. Approve sends that draft and no other (the request names its UID and Message-ID, and both must still match a pending draft in Drafts); Reject moves it to Trash; Edit opens it in Compose, where saving keeps it pending. A draft addressed to nobody, or one that could not be read in full, can be edited or rejected but not approved. One unreadable draft does not hide the rest. |
| Settings | Your name, as recipients see it in From. Kept per mail address on the server, so it follows the account across browsers. |
| Keyboard shortcuts | `j`/`k` navigate, `Enter` open, `x` select, `Esc` clear selection, `g`+`i`/`d`/`s`/`a`/`j`/`t` go to Inbox/Drafts/Sent/Archive/Junk/Trash, `c` compose, `r` reply, `a` reply all, `f` forward, `e` archive, `v` move, `#` delete (on the selection when there is one, otherwise the open message), `?` all shortcuts |
| Dark/light mode | OS preference as default, manual toggle, `localStorage` persistence, no FOUC |
| Sessions | Per-account independent sessions in SQLite (WAL, checked at startup) with NaCl secretbox credential encryption. A session is stored under a keyed hash of its ID and its CSRF token is derived from the ID, so the database file holds nothing that signs anyone in. Only the account in use is kept alive. A session for a server the installation no longer signs people in to ends on its next request. If the session store cannot be read the answer is 503, not the login page. |
| Static assets | Embedded in the binary. Templates link them with `{{asset "css/base.css"}}`, which appends a content hash (`?v=…`); hashed URLs are cached for a year, anything else revalidates by ETag. A deploy reaches browsers on the next page load. |
| Security | CSRF tokens per active session; sign-in and sign-out accept requests from the webmail's own pages only (`Sec-Fetch-Site` / `Origin`). Login rate limiting per client address. The application sends its own security headers (CSP, `nosniff`, `X-Frame-Options`, `Referrer-Policy`) and `Cache-Control: no-store` on everything behind the login, and keeps no pages in `localStorage`. Request bodies are capped before anything reads them: 1 MB, and 29 MB for Compose. `X-Real-IP`, `X-Forwarded-For` and `X-Forwarded-Proto` are believed only from this machine or `trusted_proxies`. The image proxy fetches only addresses the webmail signed for the session that opened the message, only from public addresses (checked at connect time, so DNS and redirects can't reach internal services), and passes on images only, never SVG, with `nosniff` and a sandboxing CSP. |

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

# Reverse proxies on other machines whose forwarding headers to believe.
# This machine always is.
trusted_proxies = []

# The mail server people sign in to.
[mail]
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
| `login_rate_limit_per_min` | — | `10` | Max failed login attempts per client address per minute |
| `trusted_proxies` | — | `[]` | Networks (CIDR or address) whose `X-Real-IP`, `X-Forwarded-For` and `X-Forwarded-Proto` are believed, besides this machine |
| `mail.imap_host` | `MAIL_IMAP_HOST` | — | The IMAP server people sign in to. Without one (and without `allow_other_servers`) nobody can sign in, and the login page says so |
| `mail.imap_port` | — | `993` | `143` with `starttls` |
| `mail.imap_encryption` | — | `tls` | `tls`, `starttls`, or `none` for a server on the same machine |
| `mail.smtp_host` | `MAIL_SMTP_HOST` | `imap_host` | The SMTP server mail is sent through |
| `mail.smtp_port` | — | `587` | `465` with `tls` |
| `mail.smtp_encryption` | — | `starttls` | `starttls`, `tls` or `none` |
| `mail.allow_other_servers` | — | `false` | Also sign people in to other providers: detection by domain and mail exchanger, and typed "Server settings". Meant for a personal installation, not for one that serves other people's mailboxes |
| `mail.domains` | `MAIL_DOMAINS` | `[]` | With `allow_other_servers`: domains whose addresses always use the server above, whatever is typed |

### Upgrading from the Mail Host module

Earlier versions had an optional Mail Host module (`[mailhost]` with `enabled`, `admin_key`, an admin console and one-time login links). It is gone. A config that still has the section keeps working: `mailhost.imap_host`, `mailhost.smtp_host` and `mailhost.domains` (and the `MAILHOST_IMAP_HOST`, `MAILHOST_SMTP_HOST`, `MAILHOST_DOMAINS` variables) are read as defaults for `[mail]`, the other keys are ignored, and startup logs a warning if the module was switched on.

What changes for an existing installation: the login form no longer offers "Server settings" and no longer detects other providers unless `allow_other_servers` is set, and sessions for any server other than the configured one end.

### Reverse proxy

`deploy/nginx-webmail.conf` is a sample. The proxy should pass `Host`, `X-Real-IP` and `X-Forwarded-Proto`. The application sends the security headers itself, so the proxy does not need to; if it adds a Content-Security-Policy of its own, both apply.

## License

MIT License — Copyright (c) 2026 Lars Göran Forsberg. See [LICENSE](LICENSE).
