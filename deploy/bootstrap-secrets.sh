#!/bin/sh
set -eu
umask 077

fail() {
    printf '%s\n' "$*" >&2
    exit 1
}

require_empty() {
    entries=$(find "$1" -mindepth 1 -maxdepth 1 -print -quit)
    [ -z "$entries" ] || fail "Missing source credentials with existing files in $1. Restore the source-secrets volume."
}

valid_key() {
    [ "${#1}" -eq 64 ] || return 1
    case "$1" in
        *[!0-9a-f]*) return 1 ;;
    esac
}

create_credentials() {
    for directory in /bootstrap /existing/postgres /existing/redis \
        /ready/postgres /ready/redis /ready/gateway /ready/control-plane; do
        require_empty "$directory"
    done
    if [ "$layout" = split ]; then
        require_empty /ready/engine
    fi
    if [ "$layout" != gateway-only ]; then
        require_empty /ready/reports
    fi
    staging=$(mktemp -d /bootstrap/.credentials.XXXXXX)
    trap 'rm -rf "$staging"' EXIT
    printf '%s\n' "$layout" > "$staging/layout"
    for key in $keys; do
        value=$(hexdump -v -n 32 -e '1/1 "%02x"' /dev/urandom)
        valid_key "$value" || fail "Unable to generate the $key credential."
        printf '%s\n' "$value" > "$staging/$key"
    done
    sync "$staging"/* "$staging"
    mv -T "$staging" "$master"
    sync /bootstrap
    trap - EXIT
}

verify_projection() {
    role=$1
    old_ifs=$IFS
    IFS=,
    for key in $2; do
        target="/ready/$role/$key"
        if [ -e "$target" ] || [ -L "$target" ]; then
            [ -f "$target" ] && [ ! -L "$target" ] && cmp -s "$target" "/source/$key" \
                || fail "The $role credentials differ from source-secrets. Restore the matching volumes."
        fi
    done
    IFS=$old_ifs
}

keys=$1
shift
layout=$1
case "$layout" in
    all|split|gateway-only) ;;
    *) fail "Unknown deployment layout." ;;
esac
[ -n "${keys:-}" ] || fail "Missing bootstrap credential names."
for key in $keys; do
    case "$key" in
        -*|*[!a-z0-9-]*) fail "Invalid bootstrap credential name." ;;
    esac
done

master=/bootstrap/credentials
chmod 0700 /bootstrap
exec 9< /bootstrap
flock -x 9
if [ ! -e "$master" ] && [ ! -L "$master" ]; then
    create_credentials
fi

[ -d "$master" ] && [ ! -L "$master" ] && [ -f "$master/layout" ] && [ ! -L "$master/layout" ] \
    || fail "Incomplete source credentials. Restore the source-secrets volume."
[ "$(cat "$master/layout")" = "$layout" ] || fail "Source credentials belong to a different deployment layout."
for key in $keys; do
    path="$master/$key"
    [ -f "$path" ] && [ ! -L "$path" ] || fail "Missing $key. Restore the source-secrets volume."
    value=$(cat "$path")
    valid_key "$value" && printf '%s\n' "$value" | cmp -s - "$path" \
        || fail "Invalid $key. Restore the source-secrets volume."
    ln -s "$path" "/source/$key"
done

printf 'postgres://controlplane:%s@postgres:5432/controlplane?sslmode=disable\n' \
    "$(cat /source/postgres-password)" > /source/postgres-dsn
printf 'appendonly yes\nrequirepass "%s"\n' "$(cat /source/redis-password)" > /source/redis.conf

verify_projection postgres postgres-password
verify_projection redis redis-password,redis.conf
verify_projection gateway "$2"
verify_projection control-plane "$3"
if [ "$layout" = split ]; then
    verify_projection engine "$4"
fi
/bin/sh /usr/local/bin/prepare-secrets "$@"
