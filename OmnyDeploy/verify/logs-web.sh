#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/../.."
export FRONTEND_IMAGE="${STAND_FRONTEND_IMAGE:?build the frontend first}"
node OmnyFrontend/verify/log-routing.mjs

cd OmnyFrontend
web=$(docker run -d -p 127.0.0.1::80 "$FRONTEND_IMAGE")
driver=''
cleanup() {
  if [[ -n $driver ]]; then
    kill "$driver" 2>/dev/null || true
    wait "$driver" || true
  fi
  docker rm -fv "$web" >/dev/null
}
trap cleanup EXIT
FRONTEND_URL="http://$(docker port "$web" 80/tcp)"
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
export FRONTEND_URL WEBDRIVER_URL="http://127.0.0.1:$port"
chromedriver --port="$port" &
driver=$!
for _ in {1..30}; do
  kill -0 "$driver"
  if curl -fsS "$WEBDRIVER_URL/status" >/dev/null 2>&1 && curl -fsS "$FRONTEND_URL/login" >/dev/null; then
    break
  fi
  sleep 1
done
go test -v -count=1 verify/browser_test.go
