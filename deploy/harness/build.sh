#!/usr/bin/env bash
set -euo pipefail

deployment_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
repository_dir="$(cd -- "$deployment_dir/../.." && pwd)"
build_dir="$repository_dir/.multica/harness-deploy"
requested_version="${MULTICA_BUILD_VERSION:-}"
set -a
source "${MULTICA_HARNESS_ENV_FILE:-$deployment_dir/.env}"
set +a
if [[ -n "$requested_version" && "$requested_version" != "${MULTICA_BUILD_VERSION:-}" ]]; then
  echo 'MULTICA_BUILD_VERSION must match deploy/harness/.env.' >&2
  exit 1
fi
go_version=1.26.9
go_checksum=42d158b4d8f7b61ac0a830567c940a86098fb7aac52e467a5ebec03ef5cc2f8d

[[ "$(uname -s)/$(uname -m)" == Linux/x86_64 ]] || {
  echo 'This deployment build requires Linux x86_64.' >&2
  exit 1
}
mkdir -p "$build_dir/backend/bin" "$build_dir/mcp-tools/bin"

go_bin=""
if [[ -x "/tmp/multica-go-1.26.9/go/bin/go" ]] && /tmp/multica-go-1.26.9/go/bin/go version | grep -q "go${go_version}"; then
  go_bin="/tmp/multica-go-1.26.9/go/bin/go"
elif [[ -x "/tmp/go/bin/go" ]] && /tmp/go/bin/go version | grep -q "go${go_version}"; then
  go_bin="/tmp/go/bin/go"
elif [[ -x "$build_dir/go/bin/go" ]]; then
  go_bin="$build_dir/go/bin/go"
else
  archive="$build_dir/go${go_version}.linux-amd64.tar.gz"
  if [[ ! -f "$archive" ]]; then
    curl -fL --retry 2 --connect-timeout 10 --max-time 180 \
      "https://dl.google.com/go/go${go_version}.linux-amd64.tar.gz" -o "$archive"
  fi
  printf '%s  %s\n' "$go_checksum" "$archive" | sha256sum --check
  tar -xzf "$archive" -C "$build_dir"
  go_bin="$build_dir/go/bin/go"
fi

export CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOMAXPROCS=4 GOTOOLCHAIN=local
export GOCACHE="${GOCACHE:-$build_dir/go-cache}"
if [[ -d "$HOME/go/pkg/mod" ]]; then
  export GOMODCACHE="$HOME/go/pkg/mod"
else
  export GOMODCACHE="$build_dir/go-modules"
fi
export GOPROXY=https://goproxy.cn,direct
commit="$(git -C "$repository_dir" rev-parse --short=9 HEAD)"
version="${MULTICA_BUILD_VERSION:-harness-$commit}"
build_date="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
# Compile a specialized source copy so upstream and the old instance stay intact.
source_dir="$build_dir/server-source"
rm -rf "$source_dir"
mkdir -p "$source_dir"
cp -a "$repository_dir/server/." "$source_dir/"
node "$deployment_dir/namespace-cookies.mjs" backend "$source_dir"
cd "$source_dir"
for binary in server multica migrate account-admin maintenance backfill_task_usage_hourly backfill_codex_usage_cache; do
  echo "Building $binary ($commit)"
  "$go_bin" build -p 4 \
    -ldflags "-s -w -X main.version=$version -X main.commit=$commit -X main.date=$build_date" \
    -o "$build_dir/backend/bin/$binary" "./cmd/$binary"
done

echo "Building mcp-tools ($commit)"
"$go_bin" build -p 4 \
  -ldflags "-s -w -X main.version=$version -X main.commit=$commit -X main.date=$build_date" \
  -o "$build_dir/mcp-tools/bin/mcp-tools" "./cmd/mcp-tools"
cp "$deployment_dir/Dockerfile.mcp-tools" "$build_dir/mcp-tools/Dockerfile"

if ! grep -aFq 'multica_auth_harness_23000' "$build_dir/backend/bin/server"; then
  echo 'The specialized backend binary is missing the 23000 cookie namespace.' >&2
  exit 1
fi

if [[ -d "$repository_dir/packages/harness-runtime/dist/linux-x64" ]]; then
  rm -rf "$build_dir/backend/bin/harness-runtime"
  cp -a "$repository_dir/packages/harness-runtime/dist/linux-x64" "$build_dir/backend/bin/harness-runtime"
elif [[ -d "/home/hdzk/.local/lib/multica-harness/bin/harness-runtime" ]]; then
  rm -rf "$build_dir/backend/bin/harness-runtime"
  cp -a "/home/hdzk/.local/lib/multica-harness/bin/harness-runtime" "$build_dir/backend/bin/harness-runtime"
else
  node "$repository_dir/packages/harness-runtime/scripts/package.mjs"
  rm -rf "$build_dir/backend/bin/harness-runtime"
  cp -a "$repository_dir/packages/harness-runtime/dist/linux-x64" "$build_dir/backend/bin/harness-runtime"
fi

rm -rf "$build_dir/backend/migrations"
mkdir -p "$build_dir/backend/migrations"
cp -a "$repository_dir/server/migrations/." "$build_dir/backend/migrations/"
cp "$repository_dir/LICENSE" "$repository_dir/NOTICE" "$repository_dir/docker/entrypoint.sh" "$build_dir/backend/"
cp "$deployment_dir/Dockerfile.backend" "$build_dir/backend/Dockerfile"

"$deployment_dir/compose.sh" build "$@"
