#!/bin/sh
# Builds the CLI, starts the viewer on a copy of the credit example, and runs e2e.js
# against it in headless Chrome. Needs Node and Chrome (set CHROME to override the path).
set -eu
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)

if [ ! -d "$here/node_modules/puppeteer-core" ]; then
  (cd "$here" && npm install --no-audit --no-fund --silent)
fi

work=$(mktemp -d)
pid=""
cleanup() { [ -n "$pid" ] && kill "$pid" 2>/dev/null || true; rm -rf "$work"; }
trap cleanup EXIT INT TERM

(cd "$root" && go build -o "$work/meridian" ./cmd/meridian)
cp "$root/examples/credit/graph.json" "$root/examples/credit/weightset.json" "$work/"
"$work/meridian" serve -addr 127.0.0.1:0 -store "$work/store" -weights "$work/weightset.json" "$work/graph.json" >"$work/server.log" 2>&1 &
pid=$!

url=""
for _ in $(seq 1 50); do
  url=$(grep -o 'http://127.0.0.1:[0-9]*' "$work/server.log" | head -1 || true)
  [ -n "$url" ] && break
  sleep 0.1
done
[ -n "$url" ] || { echo "viewer did not start:"; cat "$work/server.log"; exit 1; }

E2E_DIR="$work" MERIDIAN_URL="$url/" E2E_SHOTS="$here/shots" node "$here/e2e.js"
