#!/bin/sh
# Sets up the stand from the newest dump/backup/*.sql[.gz] (or WP_SQL=<file name>).
# Idempotent: a rerun imports nothing; to reload, down -v and up.
set -eu
cd /var/www/html

SQL=/backup/${WP_SQL:-$(cd /backup && ls -t *.sql *.sql.gz 2>/dev/null | head -n1)}
MY="mariadb --skip-ssl --default-character-set=utf8mb4 -h db -u wp -pwp"
OLD=https://programmer.com.ua
NEW=http://localhost:8081

echo "setup: waiting for wp-config.php"
i=0; until [ -f wp-config.php ]; do i=$((i+1)); [ $i -gt 120 ] && exit 1; sleep 1; done

# Lenient sql_mode as on the old hosting (otherwise wp_aioseo_posts rows with an empty priority and Yoast zero dates are lost).
# mysqldump --databases: CREATE DATABASE/USE are cut so the data goes to the right database.
# The wp-db-backup dump has 6 identical duplicates in wp_comments: ERROR 1062 is skipped, other errors are fatal.
import() {
	echo "setup: import $SQL -> $1"
	case "$SQL" in
	*.gz) gunzip -c "$SQL" ;;
	*) cat "$SQL" ;;
	esac | sed -E '/^(CREATE DATABASE|USE `)/d' | $MY --force --init-command="SET SESSION sql_mode='', FOREIGN_KEY_CHECKS=0" "$1" 2>/tmp/import.err || true
	codes=$(grep -o '^ERROR [0-9]*' /tmp/import.err | sort | uniq -c | tr -s ' ')
	echo "setup: import errors:${codes:- none}"
	if grep '^ERROR' /tmp/import.err | grep -qv '^ERROR 1062'; then exit 1; fi
}

has_posts() { [ -n "$($MY -N -e "SHOW TABLES FROM $1 LIKE 'wp_posts'")" ]; }

if ! has_posts wp_orig; then
	import wp_orig
fi

if ! has_posts wp; then
	import wp
	wp option update active_plugins '[]' --format=json
	wp search-replace "$OLD" "$NEW" --all-tables-with-prefix --skip-columns=guid --report-changed-only
	wp search-replace "http://programmer.com.ua" "$NEW" --all-tables-with-prefix --skip-columns=guid --report-changed-only
	wp search-replace "//www.programmer.com.ua" "//localhost:8081" --all-tables-with-prefix --skip-columns=guid --report-changed-only
	wp core update-db
	wp theme activate "$(wp theme list --field=name --status=inactive | head -n1)" || true
	wp rewrite structure '/%year%/%monthnum%/%postname%/'
fi

# Local admin for REST (app password). Real users are left alone.
if ! wp user get tablero-dump --field=ID >/dev/null 2>&1; then
	wp user create tablero-dump dump@localhost.invalid --role=administrator --user_pass="$(head -c 24 /dev/urandom | base64)" --porcelain >/dev/null
	rm -f /out/auth
fi
if [ ! -s /out/auth ]; then
	wp user application-password delete tablero-dump --all >/dev/null 2>&1 || true
	PASS=$(wp user application-password create tablero-dump wpdump --porcelain)
	printf 'tablero-dump:%s\n' "$PASS" > /out/auth
fi

wp option update blog_public 0 >/dev/null
echo "setup: ready at $NEW (plugins off: $(wp plugin list --status=active --field=name | wc -l) active)"
