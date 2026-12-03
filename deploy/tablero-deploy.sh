#!/bin/bash
# tablero-deploy — server side of the automatic deployment. Installed as /usr/local/sbin/tablero-deploy
# (0755 root) and run only as the forced command of the deploy SSH key, through sudo:
#
#   authorized_keys:  restrict,command="sudo -n /usr/local/sbin/tablero-deploy" ssh-ed25519 AAAA… tablero-deploy
#   sudoers:          Defaults!/usr/local/sbin/tablero-deploy env_keep += "SSH_ORIGINAL_COMMAND"
#                     <deploy-user> ALL=(root) NOPASSWD: /usr/local/sbin/tablero-deploy
#
# The client sends the command "<commit> <sha256>" and the linux/amd64 binary on stdin:
#
#   ssh <deploy-user>@<host> "<commit> <sha256>" < tablero
#
# The script stores the binary as /usr/local/lib/tablero/tablero-<commit>, points /usr/local/bin/tablero at it,
# restarts the service and waits until /healthz reports the commit. If it does not, the previous binary is put
# back and the script exits non-zero. It keeps the last KEEP binaries. It does nothing else.
set -euo pipefail
umask 022
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

readonly LIB=/usr/local/lib/tablero
readonly LINK=/usr/local/bin/tablero
readonly SERVICE=tablero
readonly HEALTHZ=http://127.0.0.1:9890/healthz   # listen of /etc/conf/tablero.yml
readonly WAIT=30                                 # seconds for /healthz after the restart
readonly KEEP=5                                  # binaries kept in LIB
readonly MAX_BYTES=$((200 * 1024 * 1024))
readonly LOCK=/run/lock/tablero-deploy.lock

log() { printf 'tablero-deploy: %s\n' "$*" >&2; }
die() { log "error: $*"; exit 1; }

[[ $(id -u) -eq 0 ]] || die "must run as root"

cmd=${SSH_ORIGINAL_COMMAND:-}
[[ $cmd =~ ^([0-9a-f]{7,40})\ ([0-9a-f]{64})$ ]] || die "expected command \"<commit> <sha256>\" (lowercase hex)"
commit=${BASH_REMATCH[1]}
want=${BASH_REMATCH[2]}

exec 9>"$LOCK"
flock -n 9 || die "another deployment is running"

install -d -m 0755 -o root -g root "$LIB"
tmp=$(mktemp "$LIB/.incoming.XXXXXX")
trap 'rm -f "$tmp"' EXIT

head -c $((MAX_BYTES + 1)) >"$tmp"
size=$(stat -c %s "$tmp")
((size > 0)) || die "empty binary on stdin"
((size <= MAX_BYTES)) || die "binary larger than $MAX_BYTES bytes"
got=$(sha256sum "$tmp" | cut -d' ' -f1)
[[ $got == "$want" ]] || die "sha256 mismatch: got $got, want $want"

new=$LIB/tablero-$commit
chown root:root "$tmp"
chmod 0755 "$tmp"
mv -f "$tmp" "$new"
log "stored $new ($size bytes)"

prev=$(readlink -f "$LINK" 2>/dev/null || true)

switch() {
	ln -sfn "$1" "$LINK.new"
	mv -Tf "$LINK.new" "$LINK"
}

healthy() {
	local i body
	for ((i = 0; i < WAIT; i++)); do
		body=$(curl -fsS --max-time 2 "$HEALTHZ" 2>/dev/null || true)
		[[ $body == "ok $commit" ]] && return 0
		sleep 1
	done
	log "last /healthz answer: ${body:-none}"
	return 1
}

switch "$new"
log "restarting $SERVICE on $commit (previous: ${prev:-none})"
if systemctl restart "$SERVICE" && healthy; then
	log "ok: $SERVICE runs $commit"
else
	if [[ -n $prev && -x $prev && $prev != "$new" ]]; then
		log "rollback to $prev"
		switch "$prev"
		systemctl restart "$SERVICE" || log "restart after rollback failed"
	else
		log "no previous binary to roll back to"
	fi
	die "$commit did not become healthy within ${WAIT}s"
fi

# Prune: newest KEEP binaries stay, and never the current or the previous one.
current=$(readlink -f "$LINK")
n=0
while IFS= read -r f; do
	n=$((n + 1))
	((n > KEEP)) || continue
	[[ $f == "$current" || $f == "$prev" ]] && continue
	rm -f -- "$f" && log "removed $f"
done < <(find "$LIB" -maxdepth 1 -type f -name 'tablero-*' -printf '%T@ %p\n' | sort -rn | cut -d' ' -f2-)
