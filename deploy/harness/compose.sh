#!/usr/bin/env bash
set -euo pipefail

deployment_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
repository_dir="$(cd -- "$deployment_dir/../.." && pwd)"
env_file="${MULTICA_HARNESS_ENV_FILE:-$deployment_dir/.env}"

# Pin the instance configuration even when the caller exports other projects' variables.
set -a
source "$env_file"
set +a

exec docker compose --project-directory "$repository_dir" \
  --env-file "$env_file" --project-name multica-harness \
  -f "$repository_dir/docker-compose.selfhost.yml" \
  -f "$deployment_dir/compose.yml" "$@"
