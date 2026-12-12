#!/bin/sh
set -eu

copy_files() {
    role=$1
    gid=$2
    shift 2
    chgrp "$gid" "/ready/$role"
    chmod 0750 "/ready/$role"
    old_ifs=$IFS
    IFS=,
    for key in $1; do
        tmp=$(mktemp "/ready/$role/.credential.XXXXXX")
        trap 'rm -f "$tmp"' EXIT
        cat "/source/$key" > "$tmp"
        chgrp "$gid" "$tmp"
        chmod 0440 "$tmp"
        mv -f "$tmp" "/ready/$role/$key"
        trap - EXIT
    done
    IFS=$old_ifs
    for file in "/ready/$role/"*; do
        [ -f "$file" ] || continue
        case ",$1," in
            *,"${file##*/}",*) ;;
            *) rm -f "$file" ;;
        esac
    done
}

layout=$1
copy_files postgres 70 postgres-password
copy_files redis "$(id -g redis)" redis-password,redis.conf

copy_files gateway 10001 "$2"
copy_files control-plane 10001 "$3"
case "$layout" in
    all|gateway-only) ;;
    split) copy_files engine 10001 "$4" ;;
    *) exit 2 ;;
esac
if [ "$layout" != gateway-only ]; then
    chown 10001:10001 /ready/reports
fi
