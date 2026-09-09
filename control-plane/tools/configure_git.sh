#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
expected_remote='git@github-enterprises:apigo-labs/gateway-control-plane.git'
current_remote="$(git -C "$root" remote get-url origin 2>/dev/null || true)"
case "$current_remote" in
  ''|git@github.com:apigo-labs/gateway-control-plane.git|git@github-enterprises:apigo-labs/gateway-control-plane.git|https://github.com/apigo-labs/gateway-control-plane.git) ;;
  *) echo 'Refusing to replace an origin for another repository.' >&2; exit 1 ;;
esac

git -C "$root" config --local include.path "$root/.gitconfig"
if [[ -z "$current_remote" ]]; then
  git -C "$root" remote add origin "$expected_remote"
else
  git -C "$root" remote set-url origin "$expected_remote"
fi
for role in AUTHOR COMMITTER; do
  identity="$(git -C "$root" var "GIT_${role}_IDENT")"
  case "$identity" in
    'avatr-ai <avatr@skymythos.ai> '*) ;;
    *) echo "Unexpected effective $role identity; check environment overrides." >&2; exit 1 ;;
  esac
  echo "$role: avatr-ai <avatr@skymythos.ai>"
done
git -C "$root" remote -v
