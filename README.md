# tablero

The engine behind [programmer.com.ua](https://programmer.com.ua): a hub of software projects, project news, the
archive of a WordPress blog (2007–2025) and a download archive. It replaced the WordPress site; every old address
still opens or answers with a redirect.

The look is a terminal ("instrument panel"): server-rendered HTML, a monospace TTY theme, keyboard shortcuts and a
small command line on top. The site's own texts (templates, letters) are in Russian — that is the interface of
the site, not of this repository.

## Features

- **Content in git.** Projects, news, posts and pages are Markdown files with `key: <JSON>` front matter in a
  separate content repository. The server keeps a clone, validates the whole site on every change, commits,
  pushes and swaps the in-memory site without a restart.
- **Admin over MCP.** `/mcp` (streamable HTTP) exposes 49 tools for content, files, site users, admins and
  diagnostics. Clients log in with OAuth 2.1 (dynamic registration, PKCE S256, rotating refresh tokens).
- **Web admin** at `/admin/`: site users and the file archive (browser uploads up to 50 MB), same admins and
  audit log as MCP.
- **Site accounts** for downloads: registration with e-mail confirmation, password reset, time-limited special
  access granted by an admin, rate limits, CSRF, honeypot; bcrypt (old WordPress hashes are verified and
  upgraded on login).
- **File archive** outside git with a manifest (size, sha256, access level), per-user download log, renames that
  keep the old address as a 301.
- **SEO and legacy URLs.** All 2091 addresses of the old WordPress site are covered by rules (200, 301 or 410,
  zero 404); RSS, sitemap, canonical, Open Graph, JSON-LD; in-memory full-text search with a Cmd/Ctrl+K dialog.
- **Operations.** SQLite (pure Go, no CGO) for admins, OAuth, audit, request and 404 statistics, errors;
  strict CSP without `unsafe-inline`; optional GA4 behind a consent banner; `/healthz` reports the build.

## Stack

| Part | Choice |
|---|---|
| Server | Go 1.26, `net/http` + `html/template`, no SPA; JS only as an enhancement |
| Content | git repo of Markdown + front matter (goldmark, GFM), indexed in memory |
| Admin | MCP (`github.com/modelcontextprotocol/go-sdk`) + OAuth 2.1, JWT HS256 |
| Storage | SQLite via `modernc.org/sqlite` in `data_dir` |
| Config | `cleanenv`: YAML file and `TABLERO_*` environment variables |

## Running locally

The content lives in its own repository; put a clone next to this one (or point `content.dir` elsewhere).
The site needs `taxonomy.json` and the `posts/`, `projects/`, `news/`, `pages/`, `media/` folders.

```sh
git clone <content-repo-url> ../tablero-content
cp config.example.yml config.yml          # config.yml and data/ are git-ignored
go run ./cmd/tablero -conf config.yml     # http://localhost:8080
```

Docker (the content clone is mounted from `../tablero-content`, commits made through MCP stay in the clone because
the container has no SSH key; [mailpit](https://mailpit.axllent.org/) catches the letters at
http://localhost:8025):

```sh
docker compose up --build
```

Tests:

```sh
go vet ./...
go test -race ./...    # tests over the real content use ../tablero-content or $TABLERO_CONTENT, and skip without it
```

Flags on top of the config: `-conf`, `-addr`, `-content <clone>`, `-drafts` (show news with `draft: true`),
`-telegram <url>` (discussion link under posts and news), `-log <dir>`.

## Configuration

`config.example.yml` lists every setting with its default. Secrets go into `config.yml` or the environment,
never into flags. Without `auth.jwt_secret` the `/mcp` and `/oauth` endpoints are off and the site still works.

| Setting | Environment | Default |
|---|---|---|
| `listen` | `TABLERO_LISTEN` | `:8080` |
| `public_url` | `TABLERO_PUBLIC_URL` | `http://localhost:8080` — OAuth issuer, MCP resource, canonical, RSS, sitemap |
| `telegram` | `TABLERO_TELEGRAM` | empty — no discussion link |
| `data_dir` | `TABLERO_DATA_DIR` | `data` |
| `hsts` | `TABLERO_HSTS` | `false` (enable only behind TLS) |
| `trust_proxy` | `TABLERO_TRUST_PROXY` | `false` — take the client address from `X-Forwarded-For`, from loopback only |
| `content.dir`, `remote`, `branch`, `push`, `drafts` | `TABLERO_CONTENT_DIR`, `_REMOTE`, `_BRANCH`, `_PUSH`, `TABLERO_DRAFTS` | `../tablero-content`, `origin`, `main`, `true`, `false` |
| `auth.jwt_secret`, `access_ttl`, `refresh_ttl` | `TABLERO_JWT_SECRET`, `TABLERO_ACCESS_TTL`, `TABLERO_REFRESH_TTL` | —, `1h`, `720h` |
| `mail.from`, `mail.dir` | `TABLERO_MAIL_FROM`, `TABLERO_MAIL_DIR` | `programmer.com.ua <noreply@localhost>`, `<data_dir>/mail` |
| `mail.smtp.host`, `port`, `user`, `password`, `tls` | `TABLERO_SMTP_HOST`, `_PORT`, `_USER`, `_PASSWORD`, `_TLS` | —, `587`, —, —, `starttls` (`tls` for 465, `none` for mailpit only) |
| `limits.media_bytes`, `file_bytes` | `TABLERO_MEDIA_BYTES`, `TABLERO_FILE_BYTES` | 5 MB, 50 MB |
| `analytics.ga4_id`, `gsc_verification` | `TABLERO_GA4_ID`, `TABLERO_GSC_VERIFICATION` | empty — no tag, no consent banner |

Without an SMTP host letters are written as `.eml` files to `mail.dir`.

## Content repository

Layout of the content repo:

```
projects/<slug>.md               project card, /projects/<slug>/
news/YYYY-MM-DD-<slug>.md        news item, /news/<date-slug>/ (draft: true hides it)
posts/YYYY/MM/<slug>.md          blog post, /YYYY/MM/<slug>/ (the old WordPress address)
pages/<path>.md                  standalone page, /<path>/
media/…                          images, served under /media/
taxonomy.json                    categories and tags
redirects.json                   removed posts and where their addresses point
```

On startup and on every change the whole site is validated: unknown front matter fields, project kinds and
statuses, links to posts and images, news that point to missing projects, closed-source projects that link to
code. An invalid site does not start; an invalid change is rejected.

For every MCP change the server:

1. fetches and rebases on the remote branch (offline: works locally; conflict: refuses, nothing is merged);
2. applies the change to a virtual copy and runs the full validation;
3. writes the files, commits as the admin (`Name <login@tablero>`, message `tool: file`) and pushes;
4. swaps the site in memory.

A failed push leaves the commit local, shows up in `status` and is retried every minute. Manual edits of the
clone must be committed: uncommitted changes block MCP writes; after a manual pull call the `reload` tool.

## Admins and MCP

MCP users are admins only, a table of their own, separate from site accounts. The first admin comes from the CLI:

```sh
tablero admin create <login> -conf config.yml -name "Full Name"   # password ≥ 10 chars, asked twice without echo
tablero admin passwd <login>                                     # or one line from stdin
tablero admin disable|enable <login>                             # disable revokes every session
```

Connect a client, e.g. Claude Code: `claude mcp add --transport http tablero http://localhost:8080/mcp`, then
`/mcp` → log in on `/oauth/authorize` with the admin's login and password.

OAuth 2.1: RFC 9728 / RFC 8414 metadata, dynamic client registration (RFC 7591, 10 per hour, at most 100),
PKCE S256 only, access token — JWT HS256 bound to a session, refresh token — single-use with rotation (hash in
SQLite), revocation via `/oauth/revoke`, `revoke_session` or `admin disable`. Five wrong passwords lock a login for
15 minutes; at most 20 attempts per minute overall.

| Group | Tools |
|---|---|
| News | `list_news`, `get_news`, `create_news` (draft by default), `update_news`, `set_draft`, `delete_news` |
| Projects | `list_projects`, `get_project`, `create_project`, `update_project`, `rename_project` (old address → 301), `delete_project` |
| Posts | `list_posts`, `get_post`, `create_post`, `update_post`, `delete_post` (with `to`: removed with a 301), `list_redirects` |
| Categories | `list_categories`, `create_category`, `update_category` |
| Pages | `list_pages`, `get_page`, `create_page`, `update_page` |
| Content | `upload_media` (png/jpg/gif/webp, base64), `validate`, `reload` |
| Files | `list_files`, `add_file`, `update_file`, `rename_file` (old path → 301), `delete_file`, `verify_files` |
| Site users | `list_users`, `get_user`, `grant_access`, `revoke_access`, `disable_user`, `enable_user`, `delete_user`, `resend_confirmation`, `downloads_log` |
| Admins | `list_admins`, `create_admin` (generated password shown once), `disable_admin`, `list_sessions`, `revoke_session` |
| Diagnostics | `status`, `not_found_top`, `request_stats`, `errors_tail`, `broken_links`, `audit_log` |

Every changing tool writes an audit entry: who, which client, when, what, the commit, the error. Front matter is
rewritten line by line, so untouched fields keep their original lines. Request statistics (per section: count,
average and max time) and 404s (path, referrer domain) are kept in memory and flushed to SQLite every minute;
IP addresses and User-Agents are not stored.

Other CLI commands, used when moving to a new server:

```sh
tablero users export -conf config.yml -out users.json   # site accounts (0600 file)
tablero users import -conf config.yml -in users.json
tablero files verify -conf config.yml                   # manifest vs disk, sha256
```

## Site accounts

- Pages: `/register/`, `/confirm/?t=` (a button, not a GET: mail scanners open links), `/login/`, `/reset/`,
  `/account/` (status, access, password change, deletion), `POST /logout/`. All `noindex`.
- Passwords: bcrypt, 8–72 bytes. Links are single-use: confirmation 48 h, reset 1 h, only the latest one works.
  Unconfirmed registrations are deleted after 30 days.
- Session cookie `sid` (`__Host-sid` over https): HttpOnly, SameSite=Lax, 30 days; the database keeps a sha256.
  Pages with a logged-in visitor are `private, no-store`.
- Forms: CSRF, Origin check, honeypot, signed render time; urlencoded only, up to 8 KB. Unknown e-mails cost
  one bcrypt too, so timing reveals nothing; answers never reveal whether an address is registered.
- Rate limits in memory (IPv6 by /64): 5 wrong passwords per e-mail → 15 min lock, 20 logins per minute and
  5 registrations per hour per address, 3 letters per hour per recipient, 200 letters per hour overall.
- Special access (`simple`) with an end date — granted and revoked by an admin; it expires by itself.
- Mail goes through a background queue. The protected-download log keeps user, file and time (no IP) for 90 days.

## File archive

- Files live in `<data_dir>/files/` with `manifest.json` (path, title, group, version, description, size,
  sha256, date, access, wp_id, moved_from) and are served only by the application as attachments.
- Access levels: `public`, `registered` (logged in), `simple` (active special access). Without rights the
  visitor gets a "log in" (401) or "no access" (403) page, not a 404. Protected downloads are logged.
- Renames move the file, keep its record and log, and turn the old path into a 301. Places in the content that
  still mention the old path are reported back as `refs`.
- The manifest is checked on startup (paths, fields, presence, size); `verify_files` checks sha256.

## SEO and legacy addresses

- Rules for the old WordPress addresses: [docs/redirects.md](docs/redirects.md); the address map
  `docs/urls.csv` is embedded in the binary and `TestLegacyURLs` runs every address through the handler.
- `go run ./tools/urlcheck -base <url>` checks a running server against the same map (404 → exit code 1).
- New pages: `/archive/<category>/`, `/archive/tag/<slug>/`, `/YYYY/`, `/YYYY/MM/`, `/news/<date-slug>/`.
- RSS 2.0, full text: `/feed/`, per category, tag and project. `/sitemap.xml`, `/robots.txt`.
- `<head>`: title, description, canonical from `public_url`, Open Graph, Twitter card, JSON-LD BlogPosting.
- Search `/search?q=` and `GET /search.json?q=&limit=`; the Cmd/Ctrl+K dialog uses the latter. Without JS the
  button is a plain link.
- Headers: CSP without `unsafe-inline` (the inline theme script is allowed by hash), nosniff, Referrer-Policy,
  X-Frame-Options, HSTS with `hsts: true`. `TestContentCSP` keeps the content CSP-clean.
- Static assets: `?v=<hash>` URLs are cached for a year (`immutable`), others for a day.

Interface: theme follows `prefers-color-scheme`, `[ dark ]` / `[ light ]` or the `theme` command switches it.
Keys `1`–`5` open sections, `/` focuses the command line: `ls`, `cd <section>`, `cat <project>`,
`grep <text>`, `theme`, `help`.

## Project layout

```
cmd/tablero/          entry point: server and the admin, users, files subcommands
internal/config/      config file + environment
internal/site/        content model: loading and validation over fs.FS, front matter
internal/store/       content clone: validate in memory → commit → push, live reload
internal/web/         routes, templates, static files (embedded), legacy URLs, web admin
internal/oauth/       OAuth 2.1 authorization server for MCP clients
internal/mcpserver/   MCP tools
internal/users/       site accounts, sessions, rate limits
internal/files/       download archive and its manifest
internal/mail/        letters: SMTP or .eml files, background queue
internal/search/      in-memory search index
internal/state/       SQLite: admins, clients, sessions, audit, stats, errors, users
internal/stats/       request and 404 statistics
docs/                 legacy address map (embedded) and redirect rules
deploy/               systemd unit, nginx, production config example, build and deploy scripts
tools/                one-off WordPress migration (wpdump, wp2md, wpusers, wpfiles, wpstand), urlcheck,
                      favicon and Open Graph image generators
```

The `tools/` migration commands document how the content left WordPress: `compose.wp.yml` runs the old site
locally from a backup, `wpdump` exports it to `dump/` (git-ignored), `wp2md` converts posts to Markdown,
`wpusers` and `wpfiles` move the accounts with paid access and the kept downloads. They are not needed to run
the site.

## Deployment

Native: systemd + nginx + certbot, no Docker. Every push to `main` is built by GitHub Actions and deployed over
SSH to a restricted server-side script that verifies the binary, switches a symlink, restarts the service and
rolls back if `/healthz` does not report the new commit. See [deploy/README.md](deploy/README.md).

## License

[MIT](LICENSE)
