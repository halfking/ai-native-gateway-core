#!/usr/bin/env bash
# CI-only provisioning. Never change the caller's local PostgreSQL cluster.
set -euo pipefail
if [[ $(git rev-parse --is-shallow-repository) == true ]]; then
    git fetch --unshallow origin '+refs/heads/main:refs/remotes/origin/main'
elif ! git rev-parse --verify --quiet refs/remotes/origin/main >/dev/null; then
    git fetch origin '+refs/heads/main:refs/remotes/origin/main'
fi

# Only install on ephemeral workers with a configured PostgreSQL 17 apt source.
if [[ $(uname -s) == Linux && ! -x ${PG17_BIN:-/usr/lib/postgresql/17/bin}/postgres ]]; then
    command -v apt-get >/dev/null || { echo "Preinstall PostgreSQL 17 and set PG17_BIN" >&2; exit 1; }
    elevate=()
    if (( EUID != 0 )); then elevate=(sudo -n); fi
    "${elevate[@]}" apt-get update
    "${elevate[@]}" env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        postgresql-17 postgresql-client-17
fi

# Resolve and pin the same local context that the runner will use.
unset DOCKER_CONTEXT DOCKER_HOST
host=$(docker context inspect --format '{{.Endpoints.docker.Host}}')
[[ $host == unix:///* ]] || { echo "Expected local Docker Unix socket" >&2; exit 1; }
export DOCKER_HOST="$host"
docker info >/dev/null
docker image inspect postgres:17 >/dev/null 2>&1 || docker pull postgres:17
