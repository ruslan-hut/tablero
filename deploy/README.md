# Deploying tablero

Native install on one Linux host (Ubuntu): systemd + nginx + certbot, no Docker. The application listens on
`127.0.0.1:9890`, nginx terminates TLS in front of it. Updates are deployed by GitHub Actions on every push to
`main` (section 4).

| File | On the server |
|---|---|
| `tablero.service` | `/etc/systemd/system/tablero.service` |
| `tablero.example.yml` | `/etc/conf/tablero.yml` (640 root:tablero); secrets are filled in on the server only |
| `nginx/tablero-http.conf` | `/etc/nginx/conf.d/tablero.conf` — upstream, access log without full client IPs |
| `nginx/tablero-proxy.conf` | `/etc/nginx/snippets/tablero-proxy.conf` — shared locations, MCP and upload limits |
| `nginx/programmer.com.ua.conf` | `/etc/nginx/sites-available/` — the site |
| `tablero-deploy.sh` | `/usr/local/sbin/tablero-deploy` (0755 root) — target of the deploy key |
| `build.sh` | local or CI: builds `build/tablero-<commit>-linux-amd64` |

Paths:

```
/usr/local/lib/tablero/tablero-<commit>   binaries, one per version (rollback)
/usr/local/bin/tablero                    symlink to the current one
/etc/conf/tablero.yml                     config
/var/lib/tablero/                         data_dir: tablero.db, files/ (download archive), content/ (clone)
```

The content repository needs an origin the `tablero` user can push to: a bare repo on the same host or a remote
reachable with a key of that user. `/healthz` answers `ok <commit>`.

## 1. Install (once)

```sh
# user and directories
sudo useradd --system --home-dir /var/lib/tablero --shell /usr/sbin/nologin tablero
sudo install -d -o tablero -g tablero -m 750 /var/lib/tablero /var/lib/tablero/files
sudo install -d -m 755 /usr/local/lib/tablero

# content origin as a bare repo on this host, shared through a group
ORIGIN=/srv/git/tablero-content.git              # the path in tablero.service BindPaths
sudo groupadd -f tablero-content-git
sudo usermod -aG tablero-content-git tablero     # plus the account that pushes to it by hand, if any
sudo chgrp -R tablero-content-git "$ORIGIN"
sudo chmod -R g+rwX "$ORIGIN"
sudo find "$ORIGIN" -type d -exec chmod g+s {} +
sudo git -C "$ORIGIN" config core.sharedRepository group
# if the origin lives under a home directory, give tablero traverse rights: setfacl -m u:tablero:--x <dirs>

# git as tablero: default author and trust in the shared bare repo
sudo -u tablero git config --global user.name tablero
sudo -u tablero git config --global user.email tablero@localhost
sudo -u tablero git config --global --add safe.directory "$ORIGIN"
sudo -u tablero git clone "$ORIGIN" /var/lib/tablero/content

# config from tablero.example.yml; secrets on the server
sudo install -d -m 755 /etc/conf
sudo install -m 640 -o root -g tablero tablero.example.yml /etc/conf/tablero.yml
openssl rand -hex 32        # → auth.jwt_secret; also mail.smtp.user / password

# first binary (section 3 or the deploy workflow), then the unit
sudo install -m 644 tablero.service /etc/systemd/system/tablero.service
sudo systemctl daemon-reload && sudo systemctl enable --now tablero
curl -s http://127.0.0.1:9890/healthz            # ok <commit>

# nginx and the certificate
sudo install -m 644 nginx/tablero-http.conf  /etc/nginx/conf.d/tablero.conf
sudo install -m 644 nginx/tablero-proxy.conf /etc/nginx/snippets/tablero-proxy.conf
sudo certbot certonly --nginx -d programmer.com.ua -d www.programmer.com.ua   # before enabling the site
sudo install -m 644 nginx/programmer.com.ua.conf /etc/nginx/sites-available/
sudo ln -s ../sites-available/programmer.com.ua.conf /etc/nginx/sites-enabled/
sudo nginx -t && sudo systemctl reload nginx

# the first admin
sudo -u tablero tablero admin create <login> -conf /etc/conf/tablero.yml -name "Full Name"
```

Back up `/var/lib/tablero/tablero.db` (SQLite) and `/var/lib/tablero/files/` — the download archive is not in
git. Monitor `https://<host>/healthz`.

The upload form of the web admin (`POST /admin/files/upload/`) and MCP uploads need the larger body limits and
timeouts of `tablero-proxy.conf`; without them nginx answers 413 to anything over 1 MB.

## 2. Moving data from another instance

Only site accounts and the download archive move; sessions, OAuth clients, audit, statistics and admins do not.

```sh
# on the old instance
tablero users export -conf config.yml -out users.json             # 0600 file
COPYFILE_DISABLE=1 tar -C data -czf files.tgz --exclude '._*' files  # no AppleDouble files from macOS
# copy both to the server

# on the server
sudo -u tablero tablero users import -conf /etc/conf/tablero.yml -in /tmp/users.json
sudo tar -C /var/lib/tablero -xzf /tmp/files.tgz && sudo chown -R tablero:tablero /var/lib/tablero/files
sudo -u tablero tablero files verify -conf /etc/conf/tablero.yml  # 0 problems
shred -u /tmp/users.json; rm /tmp/files.tgz
sudo systemctl restart tablero                                    # the manifest is read on startup
```

The SQLite schema only ever adds tables and columns, so an older binary runs on a newer database.

## 3. Manual update and rollback

```sh
# locally
deploy/build.sh                                        # → build/tablero-<commit>-linux-amd64
# copy it to the server, then
sudo install -m 755 /tmp/tablero-<commit>-linux-amd64 /usr/local/lib/tablero/tablero-<commit>
sudo ln -sfn /usr/local/lib/tablero/tablero-<commit> /usr/local/bin/tablero
sudo systemctl restart tablero && curl -s http://127.0.0.1:9890/healthz      # ok <commit>

# rollback: point the symlink at a previous binary
ls -t /usr/local/lib/tablero/
sudo ln -sfn /usr/local/lib/tablero/tablero-<previous> /usr/local/bin/tablero && sudo systemctl restart tablero
```

The same can be done through the deploy script with a locally built binary:
`ssh <deploy-user>@<host> "<commit> $(sha256sum <bin> | cut -d' ' -f1)" < <bin>`.

## 4. Automatic deployment

`.github/workflows/ci.yml` runs `go vet`, `go test -race` and shellcheck on every push and pull request.
`.github/workflows/deploy.yml` runs after a green CI run of a push to `main` (and by hand with
`workflow_dispatch` on `main`); pull requests, forks included, never deploy. One deployment runs at a time;
a run whose commit is no longer the tip of `main` skips itself, the newer run deploys.

The job builds linux/amd64 with `VERSION=<short commit> deploy/build.sh` and streams the binary over SSH:

```sh
ssh <deploy-user>@<host> "<commit> <sha256>" < tablero-<commit>-linux-amd64
```

On the server the key may run nothing but `tablero-deploy.sh`. The script checks the command format
(`^[0-9a-f]{7,40} [0-9a-f]{64}$`), reads at most 200 MB from stdin, verifies the sha256, installs
`/usr/local/lib/tablero/tablero-<commit>` (0755 root), switches `/usr/local/bin/tablero`, restarts the service and
waits up to 30 s for `/healthz` to answer `ok <commit>`. Otherwise it restores the previous symlink, restarts and
exits non-zero, which fails the workflow. It keeps the last 5 binaries.

### Server setup

```sh
sudo install -m 755 -o root -g root tablero-deploy.sh /usr/local/sbin/tablero-deploy
sudo useradd --create-home --shell /bin/sh tablero-deploy
ssh-keygen -t ed25519 -N '' -C tablero-deploy -f deploy_key      # on your machine; deploy_key goes to GitHub
```

`~tablero-deploy/.ssh/authorized_keys` (0600, owned by the user):

```
restrict,command="sudo -n /usr/local/sbin/tablero-deploy" ssh-ed25519 AAAA… tablero-deploy
```

`/etc/sudoers.d/tablero-deploy` (0440, check with `visudo -cf`):

```
Defaults!/usr/local/sbin/tablero-deploy env_keep += "SSH_ORIGINAL_COMMAND"
tablero-deploy ALL=(root) NOPASSWD: /usr/local/sbin/tablero-deploy
```

`HEALTHZ` at the top of the script must match `listen` in `/etc/conf/tablero.yml`.

### GitHub settings

| Kind | Name | Value |
|---|---|---|
| secret | `DEPLOY_SSH_KEY` | the private key (`deploy_key`) |
| secret | `DEPLOY_HOST` | server address |
| secret | `DEPLOY_USER` | `tablero-deploy` |
| secret | `DEPLOY_KNOWN_HOSTS` | host key lines, e.g. from `ssh-keyscan <host>` checked against the server's fingerprints |
| variable | `DEPLOY_ENABLED` | `true` turns deployment on; anything else leaves the job skipped |

The job uses the `production` environment; secrets may live there or at the repository level.
