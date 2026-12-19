# Old WordPress addresses → tablero

Rules: `internal/web/legacy.go`. Address map: [urls.csv](urls.csv) (`type,old_url,id,slug,seo_title`, every
public address of the old site, embedded in the binary by `docs/docs.go`). `TestLegacyURLs` runs all 2091
addresses through the handler; `go run ./tools/urlcheck -base <url>` checks a running server.

## urlcheck result at migration time

| Type | 200 | 301→200 | 401/403 | 410 | 404 | Total |
|---|---|---|---|---|---|---|
| post | 319 | | | | | 319 |
| post-feed | | 319 | | | | 319 |
| tag | | 173 | | | | 173 |
| tag-feed | | 173 | | | | 173 |
| category | | 12 | | | | 12 |
| category-feed | | 12 | | | | 12 |
| archive-month | 112 | | | | | 112 |
| archive-year | 18 | | | | | 18 |
| page | | 16 | | 3 | | 19 |
| feed | 1 | 5 | | | | 6 |
| home | 1 | | | | | 1 |
| attachment | | 408 | | 8 | | 416 |
| upload | | 360 | | 65 | | 425 |
| download-wpfb | | | 8 | 34 | | 42 |
| download-drainhole | | | | 43 | | 43 |
| download-ahm | | | | 1 | | 1 |
| **total** | 451 | 1478 | 8 | 154 | **0** | 2091 |

No temporary 302s. 401/403 are kept archive files: anonymous visitors get the "log in" page (401), visitors
without special access the "no access" page (403); with rights, the file itself.

## Rules

| Old address | Answer |
|---|---|
| `/YYYY/MM/slug/` | 200, the post; without the trailing slash — 301 to the slashed address |
| `/YYYY/MM/slug/` of a removed post | 301 to its `to` from `redirects.json` (below) |
| `/YYYY/MM/slug/feed/`, `amp/`, `N/`, `comment-page-N/` | 301 to the post; for a removed post straight to `to` |
| `/YYYY/MM/slug/<attachment>/` | like an attachment page (below) |
| `/YYYY/`, `/YYYY/MM/` | 200, period archive; a month emptied by removals — 301 to `/YYYY/`, an empty year — 301 to `/archive/` |
| `/YYYY/MM/DD/` | 301 to `/YYYY/MM/` |
| `/category/x/`, `/category/a/x/`, `…/page/N/` | 301 to `/archive/x/` |
| `/category/x/feed/` | 301 to `/archive/x/feed/` |
| `/tag/x/`, `…/page/N/` | 301 to `/archive/tag/x/` |
| `/tag/x/feed/` | 301 to `/archive/tag/x/feed/` |
| `/index.php` | 301 to `/`; with a query — what `/?…` answers (a WordPress query straight to its target, else 301 to `/?…`) |
| `/prostoi-uchet/`, `/prostoi-uchet` | 301 to `/projects/simple/` (old product page, not in urls.csv) |
| `/feed/` | 200, RSS; `/feed/rss/`, `/feed/rss2/`, `/feed/atom/`, `/feed/rdf/`, `/comments/feed/` — 301 to `/feed/` |
| `/?p=ID` | 301 to the post by `wp_id` (removed: to its `to`); page or attachment ids follow their rules |
| `/?page_id=ID`, `/?attachment_id=ID` | the page / attachment rule |
| `/?s=…`, `/search/…/` | 301 to `/search?q=…` |
| `/?feed=…` | 301 to `/feed/` |
| `/?cat=ID`, `/?tag=slug`, `/?m=YYYYMM` | 301 to the category / tag / period |
| `/page/N/`, `/author/…` | 301 to the home page |
| attachment page | 301 to the file in `/media/` if it was moved; else 301 to the parent post (removed: its `to`); else the parent page rule; else 410 |
| `/wp-content/uploads/…` | 301 to `/media/…` if the file exists (resized `-WxH` copies go to the full size); else 410 |
| `/wp-content/gallery/…` | 301 to `/media/gallery/…` or 410 |
| `/wp-content/plugins\|themes\|cache/…` | 410, empty body |
| `/files/<path>` of a kept file | the file under the access rules; without rights 401/403 with login links |
| `/?wpfb_dl=ID` of a kept file | 301 to `/files/<path>` |
| `/files/<dropped>`, `/?wpfb_dl=<dropped>`, `/download/<file>`, `/dl/…` | 410 |
| `/wp-admin…`, `/wp-login.php`, `/xmlrpc.php`, `/wp-json/…`, `/?rest_route=…`, `/wp-includes/…`, `wp-cron.php` etc. | 410, empty body; not counted in 404 statistics |
| `POST /`, `OPTIONS /` and other methods but GET/HEAD on `/` | 405 with `Allow: GET, HEAD`; not counted in 404 statistics |
| `/sitemap_index.xml`, `/wp-sitemap.xml` | 301 to `/sitemap.xml` |

## Removed posts

A post is removed over MCP with `delete_post path=/YYYY/MM/slug/ to=<address>`: one commit deletes
`posts/YYYY/MM/slug.md` and adds an entry to `redirects.json` of the content repo:

```json
{
  "posts": [
    {"from": "/2009/07/some-post/", "to": "/archive/versions/#v4-79", "wp_id": 330, "title": "…", "date": "2026-12-04"}
  ]
}
```

- `to` is a page of the site: a post, a `pages/` page, a project, a published news item, a category, a tag, a
  year or month with posts, or a section (`/`, `/projects/`, `/news/`, `/archive/`, `/archive/tag/`, `/files/`,
  `/whoami/`, `/feed/`); a `#…` fragment is allowed and not checked.
- `site.Load` rejects: `from` that is a live post; a missing target; a target that is another removed post (chain,
  loop); a duplicate `from`; a `wp_id` held by a live post. `list_redirects` lists them.
- A removed post leaves listings (categories, tags, periods), counters, RSS, sitemap and search.
- Links to a removed post inside texts are fine (the 301 works); `delete_post` reports them as `refs`, and
  `broken_links` does not count them. A project's `posts:` or a news item's `post:` pointing to it is an error:
  fix those first.
- Without `to`, `delete_post` deletes the post and its address answers 404.
- `urlcheck -content <clone>` checks that removed posts from urls.csv (post, post-feed) answer 301 and land on
  their target.

A page in `pages/archive/<name>.md` opens at `/archive/<name>/` unless `<name>` is a category or `tag`; pages
deeper than that or inside site sections (`/projects/`, `/news/`, `/files/`, periods) are rejected by
`site.Load`. Pages under `/archive/` are listed on `/archive/`.

## The 19 WordPress pages

| Address | Title | Answer | Why |
|---|---|---|---|
| `/about/` | About the author | 301 `/whoami/` | same meaning |
| `/about/politika-konfidencialnosti/` | Privacy policy (RU) | 301 `/privacy/` | text moved unchanged (`pages/privacy.md`) |
| `/about/privacy-policy/` | Privacy policy (EN) | 301 `/privacy/en/` | text moved unchanged (`pages/privacy/en.md`) |
| `/android/` | Android apps | 301 `/projects/` | the project catalog |
| `/android/agent-user-manual/` | Agent user manual | 301 `/projects/agent/` | card of the same app |
| `/android/podklyuchenie-…-agent/` | Connecting a user through Agent | 301 `/projects/agent/` | same |
| `/download/` | Downloads | 301 `/files/` | the files section |
| `/fajly/` | Files | 301 `/files/` | the files section |
| `/download/buxuchet-dlya-ukrainy/` | download group | 301 `/files/` | the archive has one list, no groups |
| `/download/prostoj-uchet-8/` | download group | 301 `/files/` | same |
| `/download/servis/` | download group | 301 `/files/` | same |
| `/download/torgovlya/` | download group | 301 `/files/` | same |
| `/download/universalnye-obrabotki/` | download group | 301 `/files/` | same |
| `/download/zoloto-…/` | download group | 301 `/files/` | same |
| `/download/download-err/` | download error | 410 | plugin service page |
| `/download/error-vip/` | access denied | 410 | plugin service page |
| `/kupit/` | payment | 410 | nothing is sold on the site |
| `/opisanie/` | product description | 301 `/archive/prostoj-uchet/` | category of the same name |
| `/opisanie/prostoi-uchet/` | product description (1C 7.7) | 301 `/archive/prostoj-uchet/` | same |
