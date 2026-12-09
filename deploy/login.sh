#!/usr/bin/env bash
# Log docker in to GHCR so private images can be pulled.
#
# Needs a GitHub Personal Access Token with the `read:packages` scope:
#   https://github.com/settings/tokens -> Generate new token (classic)
#
# The token is read without echo and piped to `docker login --password-stdin`,
# so it never lands in your shell history or in `ps` output.

set -euo pipefail

REGISTRY="ghcr.io"
DEFAULT_USER="rreinger0328"

if ! command -v docker >/dev/null 2>&1; then
  echo "docker not found on PATH" >&2
  exit 1
fi

GH_USER="${GHCR_USER:-${GITHUB_USER:-}}"
if [ -z "$GH_USER" ]; then
  printf 'GitHub username [%s]: ' "$DEFAULT_USER"
  read -r GH_USER
  GH_USER="${GH_USER:-$DEFAULT_USER}"
fi

echo "Logging in to ${REGISTRY} as ${GH_USER}"
echo "Paste a Personal Access Token with the 'read:packages' scope."
echo "(input is hidden, nothing is echoed)"

# -s silences echo so the token is not printed as it is typed.
printf 'Token: '
read -rs GHCR_TOKEN
echo
if [ -z "$GHCR_TOKEN" ]; then
  echo "empty token" >&2
  exit 1
fi

# Read first, then pipe. Piping the `read` itself would run it in a subshell
# and docker would receive nothing.
if ! printf '%s' "$GHCR_TOKEN" | docker login "$REGISTRY" -u "$GH_USER" --password-stdin; then
  echo "login failed: check the token has read:packages scope and is not expired" >&2
  unset GHCR_TOKEN
  exit 1
fi

unset GHCR_TOKEN
echo "Logged in to ${REGISTRY}."

# Prove it works against the actual package rather than guessing.
IMAGE="${IMAGE:-$REGISTRY/$GH_USER/ggggggg:latest}"
echo "Checking ${IMAGE} ..."
if docker manifest inspect "$IMAGE" >/dev/null 2>&1; then
  echo "OK: $IMAGE is reachable."
  echo "Pull it with: docker pull $IMAGE"
else
  echo "Note: $IMAGE not found yet."
  echo "The Actions workflow publishes it after the first successful build."
  echo "Until then use the local build fallback:"
  echo "  cd deploy && docker compose up -d --build"
fi
