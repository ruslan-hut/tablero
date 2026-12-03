# tablero

Engine of programmer.com.ua (replaced WordPress). Features, stack, config — `README.md`; deployment — `deploy/README.md`.

- Tasks live in Pulso (project tablero). Progress goes in task comments.
- Go: stdlib only until something else is really needed; the server renders HTML, JS is only an enhancement
  (shortcuts, command line).
- Old WordPress addresses (`/YYYY/MM/slug/`) must keep opening or answer 301.
- The repo is public: no IPs, server names, internal paths, task keys, client names or secrets in code, docs or
  commit messages. Docs and code comments are in English; site texts (templates, letters) stay Russian.
- `origin` is GitHub (`ruslan-hut/tablero`). A push to `main` deploys to production (CI → deploy workflow):
  ask before pushing to `main`.
- Remote `azno-archive` is the private archive of the full pre-publication history: read only, do not push.
- WordPress exports go to `dump/` (git-ignored); only converted content goes to git.
- Content is a separate repo `tablero-content` (clone in `../tablero-content`); edit it through the site's MCP
  server (commit + push). `config.yml` and `data/` are local, not in git.
