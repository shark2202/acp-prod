#!/usr/bin/env bash
# Build the integrated ACP Prod delivery binary (CLI + runtime + embedded WebUI).
#
#   scripts/build-app.sh [VERSION]
#
# Requires Node/npm for webui and Go for the binary. The WebUI build output is
# copied into app/webui/dist, then embedded with the appassets build tag.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
VERSION="${1:-${VERSION:-$(git -C "$ROOT" describe --tags --always --dirty 2>/dev/null || echo dev)}}"

cd "$ROOT"

echo "==> webui install"
# The integrated app acceptance runs the browser smoke after this build; keep
# devDependencies (Playwright) installed or the smoke would fail with a missing
# module even though the production bundle is fine.
(cd webui && NODE_ENV=development npm ci --include=dev --no-audit --no-fund)

echo "==> webui build"
(cd webui && npm run build)

echo "==> stage embedded assets"
rm -rf app/webui/dist
mkdir -p app/webui/dist
touch app/webui/dist/.gitkeep
cp -R webui/dist/. app/webui/dist/

echo "==> go build app ($VERSION)"
mkdir -p app/dist
CGO_ENABLED=0 go build \
  -tags appassets \
  -trimpath \
  -ldflags "-s -w -X main.version=${VERSION}" \
  -o app/dist/app \
  ./app

echo "==> built app/dist/app"
shasum -a 256 app/dist/app
