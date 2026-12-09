#!/bin/bash
# Usage: scripts/install-cli.sh [path/to/TailBox.app]
set -euo pipefail

APP=${1:-}
if [[ -z $APP ]]; then
  for c in /Applications/TailBox.app "$HOME/Applications/TailBox.app" "$(cd "$(dirname "$0")/.." && pwd)/dist/TailBox.app"; do
    if [[ -x $c/Contents/Resources/tailbox ]]; then APP=$c; break; fi
  done
fi
BIN=$APP/Contents/Resources/tailbox
if [[ -z $APP || ! -x $BIN ]]; then
  echo "TailBox.app을 찾지 못했습니다. 경로를 인자로 주세요: $0 /Applications/TailBox.app" >&2
  exit 1
fi

BIN=$(cd "$APP" && pwd)/Contents/Resources/tailbox
mkdir -p "$HOME/.local/bin"
ln -sf "$BIN" "$HOME/.local/bin/tailbox"
echo "링크 완료: ~/.local/bin/tailbox -> $BIN"
case ":$PATH:" in
  *":$HOME/.local/bin:"*) ;;
  *) echo "PATH에 ~/.local/bin이 없습니다. ~/.zshrc에 추가하세요: export PATH=\"\$HOME/.local/bin:\$PATH\"" ;;
esac
