#!/usr/bin/env sh
set -eu

SERVER="${1:-}"
TOKEN="${2:-${AGENT_TOKEN:-rat-token-123}}"

if [ -z "$SERVER" ]; then
  echo "Использование: ./build.sh https://ваш-сервис.onrender.com [токен_агента]" >&2
  exit 1
fi
SERVER="${SERVER%/}"

ROOT="$(cd "$(dirname "$0")" && pwd)"
cd "$ROOT"

GO="${GO:-}"
if [ -z "$GO" ]; then
  if command -v go >/dev/null 2>&1; then
    GO="go"
  else
    TOOL="$ROOT/.toolchain"
    GO="$TOOL/go/bin/go"
    if [ ! -x "$GO" ]; then
      echo "Go не найден, скачиваю локально в .toolchain ..."
      GO_VER="1.27.5"
      case "$(uname -s)" in
        Linux) GOOS_NAME=linux ;;
        Darwin) GOOS_NAME=darwin ;;
        *) echo "Неизвестная ОС: $(uname -s)" >&2; exit 1 ;;
      esac
      case "$(uname -m)" in
        x86_64|amd64) GOARCH_NAME=amd64 ;;
        aarch64|arm64) GOARCH_NAME=arm64 ;;
        *) echo "Неизвестная архитектура: $(uname -m)" >&2; exit 1 ;;
      esac
      mkdir -p "$TOOL"
      URL="https://go.dev/dl/go${GO_VER}.${GOOS_NAME}-${GOARCH_NAME}.tar.gz"
      if command -v curl >/dev/null 2>&1; then
        curl -fsSL "$URL" -o "$TOOL/go.tgz"
      else
        wget -qO "$TOOL/go.tgz" "$URL"
      fi
      tar -C "$TOOL" -xzf "$TOOL/go.tgz"
      rm -f "$TOOL/go.tgz"
    fi
  fi
fi

export GOCACHE="${GOCACHE:-$ROOT/.gocache}"
export CGO_ENABLED=0
export GOFLAGS=-mod=mod

mkdir -p dist

build_agent() {
  out="$1"
  goos="$2"
  goarch="$3"
  echo "Сборка dist/$out ..."
  GOOS="$goos" GOARCH="$goarch" "$GO" build -trimpath \
    -ldflags "-s -w -H windowsgui -X 'main.defaultServer=$SERVER' -X 'main.defaultToken=$TOKEN'" \
    -o "dist/$out" ./cmd/agent
}

build_agent "rat-windows-x64.exe" windows amd64
build_agent "rat-windows-x86.exe" windows 386

echo
echo "Готово:"
echo "  dist/rat-windows-x64.exe  (Windows 10/11 x64)"
echo "  dist/rat-windows-x86.exe  (Windows x86)"
echo "Сервер: $SERVER"
echo "Токен:  $TOKEN"
