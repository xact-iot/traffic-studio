#!/usr/bin/env bash
# Builds the Traffic Studio release archives into build/release:
#
#   traffic-studio-<version>-linux-amd64.tar.gz
#   traffic-studio-<version>-linux-arm64.tar.gz
#   traffic-studio-<version>-windows-amd64.zip
#   SHA256SUMS
#
# Each archive holds one traffic-studio/ folder, which is unpacked into the
# XACT installation directory and installed with install.sh or install.bat
# (see docs/installation-guide.md).
#
# Usage: release/build-release.sh [-v VERSION] [-t OS/ARCH]... [--skip-tests]
set -euo pipefail
cd "$(dirname "$0")/.."

version=""
targets=()
run_tests=true
while [[ $# -gt 0 ]]; do
  case "$1" in
    -v|--version) version="$2"; shift 2 ;;
    -t|--target) targets+=("$2"); shift 2 ;;
    --skip-tests) run_tests=false; shift ;;
    -h|--help) sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done
if [[ -z "$version" ]]; then
  version="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"
fi
if [[ ! "$version" =~ ^[A-Za-z0-9._+-]+$ ]]; then
  echo "invalid version: $version" >&2
  exit 2
fi
if [[ ${#targets[@]} -eq 0 ]]; then
  targets=(linux/amd64 linux/arm64 windows/amd64)
fi
command -v zip >/dev/null || { echo "zip is required for the Windows archive" >&2; exit 1; }

if [[ "$run_tests" == true ]]; then
  echo "Running tests..."
  go vet ./...
  go test -timeout 30m ./... # the SUMO integration tests take over 10 minutes
fi

out=build/release
rm -rf "$out"
mkdir -p "$out"
stage_root="$(mktemp -d)"
trap 'rm -rf "$stage_root"' EXIT

for target in "${targets[@]}"; do
  os="${target%/*}"
  arch="${target#*/}"
  exe=""
  [[ "$os" == windows ]] && exe=".exe"
  echo "Building $os/$arch..."

  stage="$stage_root/$os-$arch/traffic-studio"
  mkdir -p "$stage/plugins/applications" "$stage/plugins/widgets" "$stage/plugins/map-layer" "$stage/docs"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
    -ldflags "-s -w -X main.version=$version" -o "$stage/traffic-studio$exe" ./cmd/traffic-studio

  # Plugins in the layout of XACT's plugin directory; install copies them.
  cp plugins/applications/traffic.json "$stage/plugins/applications/"
  cp plugins/widgets/traffic-studio/*.js "$stage/plugins/widgets/"
  cp plugins/map-layer/*.js "$stage/plugins/map-layer/"

  cp .env.example "$stage/.env.example"
  cp LICENSE "$stage/"
  cp docs/installation-guide.md docs/user-guide.md "$stage/docs/"
  cp docs/cap/README.md "$stage/docs/control-adapter-protocol.md"
  echo "$version" > "$stage/VERSION"
  if [[ "$os" == windows ]]; then
    cp release/start.bat release/install.bat "$stage/"
    # Notepad and cmd.exe expect CRLF line ends.
    sed -i 's/\r\{0,1\}$/\r/' "$stage/.env.example"
  else
    cp release/start.sh release/install.sh "$stage/"
  fi

  find "$stage" -type d -exec chmod 755 {} +
  find "$stage" -type f -exec chmod 644 {} +
  chmod 755 "$stage/traffic-studio$exe"
  [[ "$os" == windows ]] || chmod 755 "$stage/start.sh" "$stage/install.sh"

  name="traffic-studio-$version-$os-$arch"
  if [[ "$os" == windows ]]; then
    (cd "$stage/.." && zip -q -r -X "$OLDPWD/$out/$name.zip" traffic-studio)
  else
    tar -C "$stage/.." --owner=0 --group=0 --numeric-owner --sort=name -czf "$out/$name.tar.gz" traffic-studio
  fi
done

(cd "$out" && sha256sum -- * > SHA256SUMS)
echo
echo "Release $version:"
ls -lh "$out"
