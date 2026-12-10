#!/usr/bin/env bash
# The stable registry belongs to joyautomation even when CI runs in a fork.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

cat >"$tmp/git" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
case "$4" in
  origin) tags=(0.18.0) ;;
  https://github.com/joyautomation/nautilus.git) tags=(0.20.0 0.9.0) ;;
  *) exit 2 ;;
esac
for tag in "${tags[@]}"; do
  printf '0123456789\trefs/tags/vscode-v%s\n' "$tag"
done
EOF
chmod +x "$tmp/git"
export PATH="$tmp:$PATH"
export VSCODE_REGISTRY_FIXTURE="$tmp/registries"
cat >"$VSCODE_REGISTRY_FIXTURE" <<'EOF'
mkt_ok=true
mkt_pre=0.21.3
mkt_stable=0.20.0
ovsx_ok=true
ovsx_pre=0.21.3
ovsx_stable=0.20.0
EOF

GITHUB_REPOSITORY=example/nautilus "$here/vscode-channel-guard.sh" sync 0.21.3
if GITHUB_REPOSITORY=joyautomation/nautilus "$here/vscode-channel-guard.sh" sync 0.21.3 >"$tmp/out"; then
  echo "The publisher's CI accepted a release ahead of its stable tags" >&2
  exit 1
fi
grep -Fq 'highest vscode-v* tag is 0.18.0' "$tmp/out"
