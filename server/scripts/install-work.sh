#!/usr/bin/env bash
# MewHub Work Mode One-Click Bootstrapper (Linux & macOS)
# Docs: https://github.com/mizaawa/mewhub/blob/main/docs/work-mode.md
set -euo pipefail

REPO_OWNER="mizaawa"
REPO_NAME="mewhub"
MANIFEST_BASE_URL="https://github.com/${REPO_OWNER}/${REPO_NAME}/releases/latest/download/workpack-manifest.json"

PORT="8443"
DOMAIN=""
MIRROR=""
CHANNEL="stable"
BUNDLE=""
WITH_DOCKER="false"
WITH_DEV_TOOLS="false"
SKIP_TOOLCHAINS="false"
GO_VERSION="1.24.3"
NODE_VERSION="22.14.0"
NON_INTERACTIVE="false"
MEWHUB_HOME="${MEWHUB_HOME:-}"
PINNED_PUBKEY="${MEWHUB_WORKPACK_PUBKEY:-}"

log()  { printf '[mewhub-install] %s\n' "$*"; }
warn() { printf '[mewhub-install] WARNING: %s\n' "$*" >&2; }
die()  { printf '[mewhub-install] ERROR: %s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
Usage: install-work.sh [OPTIONS]

Options:
  --port <PORT>          HTTPS/WSS listen port (default: 8443)
  --domain <DOMAIN>      Optional domain name for TLS certificate
  --mirror <PREFIX>      Optional GitHub download mirror prefix (e.g. https://ghproxy.net/)
  --channel <CHANNEL>    Release channel: stable or beta (default: stable)
  --bundle <FILE>        Install offline from a local MewHub-WorkPack-*.tar.gz file
  --home <DIR>           Override MEWHUB_HOME installation directory
  --with-docker          Install and enable Docker container isolation if missing
  --with-dev-tools       Install common developer toolchains (python3, node, ripgrep, gcc)
  --skip-toolchains      Skip installing built-in Go and Node.js toolchains
  --go-version <VER>     Go version to install when missing (default: 1.24.3)
  --node-version <VER>   Node.js LTS version to install when missing (default: 22.14.0)
  --non-interactive      Run without interactive prompts
  --pubkey <BASE64>      Optional Ed25519 public key to enforce manifest .sig verification
  -h, --help             Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --port)
      [[ $# -ge 2 ]] || die "--port requires a value"
      PORT="$2"
      shift 2
      ;;
    --domain)
      [[ $# -ge 2 ]] || die "--domain requires a value"
      DOMAIN="$2"
      shift 2
      ;;
    --mirror)
      [[ $# -ge 2 ]] || die "--mirror requires a value"
      MIRROR="$2"
      shift 2
      ;;
    --channel)
      [[ $# -ge 2 ]] || die "--channel requires a value"
      CHANNEL="$2"
      shift 2
      ;;
    --bundle)
      [[ $# -ge 2 ]] || die "--bundle requires a file path"
      BUNDLE="$2"
      shift 2
      ;;
    --home)
      [[ $# -ge 2 ]] || die "--home requires a directory path"
      MEWHUB_HOME="$2"
      shift 2
      ;;
    --with-docker)
      WITH_DOCKER="true"
      shift
      ;;
    --with-dev-tools)
      WITH_DEV_TOOLS="true"
      shift
      ;;
    --skip-toolchains)
      SKIP_TOOLCHAINS="true"
      shift
      ;;
    --go-version)
      [[ $# -ge 2 ]] || die "--go-version requires a value"
      GO_VERSION="$2"
      shift 2
      ;;
    --node-version)
      [[ $# -ge 2 ]] || die "--node-version requires a value"
      NODE_VERSION="$2"
      shift 2
      ;;
    --non-interactive)
      NON_INTERACTIVE="true"
      shift
      ;;
    --pubkey)
      [[ $# -ge 2 ]] || die "--pubkey requires a base64 key"
      PINNED_PUBKEY="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      die "Unknown option: $1 (use --help for usage)"
      ;;
  esac
done

SUDO=""
if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
  if command -v sudo >/dev/null 2>&1; then
    SUDO="sudo"
  fi
fi

detect_platform() {
  local raw_os raw_arch
  raw_os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  raw_arch="$(uname -m | tr '[:upper:]' '[:lower:]')"

  case "$raw_os" in
    linux*)  OS="linux" ;;
    darwin*) OS="darwin" ;;
    *)       die "Unsupported operating system: $raw_os" ;;
  esac

  case "$raw_arch" in
    x86_64|amd64)   ARCH="x86_64" ;;
    aarch64|arm64)  ARCH="arm64" ;;
    *)              ARCH="$raw_arch" ;;
  esac

  PLATFORM="${OS}-${ARCH}"
  if [[ -z "$MEWHUB_HOME" ]]; then
    if [[ "$OS" == "linux" && "${EUID:-$(id -u)}" -eq 0 ]]; then
      MEWHUB_HOME="/opt/mewhub"
    else
      MEWHUB_HOME="${HOME}/.local/share/mewhub"
    fi
  fi
}

detect_pkg_manager() {
  if command -v apt-get >/dev/null 2>&1; then
    PKG_MGR="apt"
  elif command -v dnf >/dev/null 2>&1; then
    PKG_MGR="dnf"
  elif command -v yum >/dev/null 2>&1; then
    PKG_MGR="yum"
  elif command -v apk >/dev/null 2>&1; then
    PKG_MGR="apk"
  elif command -v pacman >/dev/null 2>&1; then
    PKG_MGR="pacman"
  elif command -v brew >/dev/null 2>&1; then
    PKG_MGR="brew"
  else
    PKG_MGR="none"
  fi
}

run_root() {
  if [[ "${EUID:-$(id -u)}" -eq 0 ]]; then
    "$@"
  elif [[ -n "$SUDO" ]]; then
    $SUDO "$@"
  else
    warn "Skipping privileged command (no root/sudo): $*"
    return 1
  fi
}

pkg_install() {
  local pkgs=("$@")
  [[ ${#pkgs[@]} -gt 0 ]] || return 0
  log "Installing missing packages via ${PKG_MGR}: ${pkgs[*]}"
  case "$PKG_MGR" in
    apt)
      run_root env DEBIAN_FRONTEND=noninteractive apt-get update -qq || true
      run_root env DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "${pkgs[@]}"
      ;;
    dnf)
      run_root dnf install -y -q "${pkgs[@]}"
      ;;
    yum)
      run_root yum install -y -q "${pkgs[@]}"
      ;;
    apk)
      run_root apk add --no-cache "${pkgs[@]}"
      ;;
    pacman)
      run_root pacman -Sy --noconfirm --needed "${pkgs[@]}"
      ;;
    brew)
      brew install "${pkgs[@]}"
      ;;
    *)
      warn "No supported package manager detected; please install manually: ${pkgs[*]}"
      ;;
  esac
}

ensure_dependencies() {
  local missing=()
  command -v curl >/dev/null 2>&1 || missing+=(curl)
  command -v tar  >/dev/null 2>&1 || missing+=(tar)
  command -v gzip >/dev/null 2>&1 || missing+=(gzip)
  command -v git  >/dev/null 2>&1 || missing+=(git)
  command -v tmux >/dev/null 2>&1 || missing+=(tmux)

  if [[ "$OS" == "linux" ]]; then
    if [[ ! -f /etc/ssl/certs/ca-certificates.crt && ! -f /etc/pki/tls/certs/ca-bundle.crt ]]; then
      missing+=(ca-certificates)
    fi
    if ! command -v bwrap >/dev/null 2>&1; then
      missing+=(bubblewrap)
    fi
  fi

  if [[ ${#missing[@]} -gt 0 ]]; then
    pkg_install "${missing[@]}" || warn "Some optional dependencies could not be installed automatically."
  fi

  if [[ "$OS" == "linux" ]]; then
    configure_ubuntu_apparmor_bwrap
  fi

  if [[ "$WITH_DOCKER" == "true" ]] && ! command -v docker >/dev/null 2>&1; then
    install_docker
  fi

  if [[ "$WITH_DEV_TOOLS" == "true" ]]; then
    install_dev_tools
  fi
}

configure_ubuntu_apparmor_bwrap() {
  local restrict_file="/proc/sys/kernel/apparmor_restrict_unprivileged_userns"
  if [[ -r "$restrict_file" ]] && [[ "$(cat "$restrict_file" 2>/dev/null || echo 0)" == "1" ]]; then
    if [[ -d /etc/apparmor.d && ! -f /etc/apparmor.d/mewhub-bwrap ]]; then
      log "Detected Ubuntu 24.04+ AppArmor userns restriction; configuring bwrap profile..."
      local profile_tmp
      profile_tmp="$(mktemp)"
      cat >"$profile_tmp" <<'EOF'
abi <abi/4.0>,
include <tunables/global>

profile mewhub-bwrap /usr/bin/bwrap flags=(unconfined) {
  userns,
  include if exists <local/mewhub-bwrap>
}
EOF
      if run_root cp "$profile_tmp" /etc/apparmor.d/mewhub-bwrap; then
        run_root chmod 0644 /etc/apparmor.d/mewhub-bwrap || true
        if command -v apparmor_parser >/dev/null 2>&1; then
          run_root apparmor_parser -r /etc/apparmor.d/mewhub-bwrap || warn "Failed to reload AppArmor profile; bwrap may fall back."
        fi
      fi
      rm -f "$profile_tmp"
    fi
  fi
}

install_docker() {
  log "Installing Docker (--with-docker)..."
  case "$PKG_MGR" in
    apt)    pkg_install docker.io docker-compose-plugin || pkg_install docker.io || true ;;
    dnf|yum) pkg_install docker || true ;;
    apk)    pkg_install docker docker-cli-compose || true ;;
    pacman) pkg_install docker docker-compose || true ;;
    brew)   warn "On macOS, please install Docker Desktop or OrbStack manually." ;;
    *)      warn "Cannot auto-install Docker without a supported package manager." ;;
  esac
  if [[ "$OS" == "linux" ]] && command -v systemctl >/dev/null 2>&1; then
    run_root systemctl enable --now docker >/dev/null 2>&1 || true
  fi
}

install_dev_tools() {
  log "Installing developer toolchains (--with-dev-tools)..."
  case "$PKG_MGR" in
    apt)    pkg_install python3 python3-venv python3-pip nodejs npm ripgrep build-essential || true ;;
    dnf|yum) pkg_install python3 nodejs npm ripgrep gcc gcc-c++ make || true ;;
    apk)    pkg_install python3 py3-pip nodejs npm ripgrep build-base || true ;;
    pacman) pkg_install python nodejs npm ripgrep base-devel || true ;;
    brew)   pkg_install python3 node ripgrep || true ;;
    *)      warn "Skipping dev tools installation (unsupported package manager)." ;;
  esac
}

apply_mirror() {
  local url="$1"
  if [[ -z "$MIRROR" ]]; then
    printf '%s' "$url"
    return
  fi
  if [[ "$MIRROR" == *"{url}"* ]]; then
    printf '%s' "${MIRROR//\{url\}/$url}"
    return
  fi
  local prefix="${MIRROR%/}"
  printf '%s/%s' "$prefix" "$url"
}

compute_sha256() {
  local file="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$file" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$file" | awk '{print $1}'
  elif command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$file" | awk '{print $NF}'
  else
    die "Neither sha256sum, shasum, nor openssl is available to verify checksums"
  fi
}

verify_manifest_sig_if_configured() {
  local manifest_file="$1"
  local sig_file="$2"
  [[ -n "$PINNED_PUBKEY" ]] || return 0
  [[ -s "$sig_file" ]] || die "Pinned public key set, but workpack-manifest.json.sig is missing or empty"

  if command -v python3 >/dev/null 2>&1; then
    python3 - "$PINNED_PUBKEY" "$manifest_file" "$sig_file" <<'PY' || die "Ed25519 manifest signature verification failed"
import base64, sys
pub_b64, mpath, spath = sys.argv[1], sys.argv[2], sys.argv[3]
def dec(s):
    s = s.strip().replace('-', '+').replace('_', '/')
    s += '=' * ((4 - len(s) % 4) % 4)
    return base64.b64decode(s)
try:
    from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PublicKey
except ImportError:
    sys.stderr.write("python cryptography module not installed; deferring strict signature verify to mewhubctl\n")
    sys.exit(0)
pub = Ed25519PublicKey.from_public_bytes(dec(pub_b64))
pub.verify(dec(open(spath, 'r', encoding='utf-8').read()), open(mpath, 'rb').read())
PY
  else
    warn "python3 not found for shell-level Ed25519 check; mewhubctl will enforce verification."
  fi
}

parse_manifest_fields() {
  local manifest_file="$1"
  local plat="$2"
  if command -v jq >/dev/null 2>&1; then
    PACK_VERSION="$(jq -r '.pack_version // empty' "$manifest_file")"
    ARTIFACT_URL="$(jq -r --arg p "$plat" '.artifacts[$p].url // empty' "$manifest_file")"
    ARTIFACT_SHA="$(jq -r --arg p "$plat" '.artifacts[$p].sha256 // empty' "$manifest_file")"
  elif command -v python3 >/dev/null 2>&1; then
    eval "$(python3 - "$manifest_file" "$plat" <<'PY'
import json, shlex, sys
data = json.load(open(sys.argv[1], 'r', encoding='utf-8'))
plat = sys.argv[2]
art = (data.get('artifacts') or {}).get(plat) or {}
print(f"PACK_VERSION={shlex.quote(str(data.get('pack_version', '')))}")
print(f"ARTIFACT_URL={shlex.quote(str(art.get('url', '')))}")
print(f"ARTIFACT_SHA={shlex.quote(str(art.get('sha256', '')))}")
PY
)"
  else
    PACK_VERSION="$(sed -n 's/.*"pack_version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$manifest_file" | head -n1)"
    ARTIFACT_URL="$(awk -v p="\"$plat\"" 'index($0,p){f=1} f && /"url"/{gsub(/.*"url"[[:space:]]*:[[:space:]]*"/,""); gsub(/".*/,""); print; exit}' "$manifest_file")"
    ARTIFACT_SHA="$(awk -v p="\"$plat\"" 'index($0,p){f=1} f && /"sha256"/{gsub(/.*"sha256"[[:space:]]*:[[:space:]]*"/,""); gsub(/".*/,""); print; exit}' "$manifest_file")"
  fi
}

build_from_source_fallback() {
  warn "Platform ${PLATFORM} has no prebuilt WorkPack binary; building mewhubd/mewhubctl/mewhub-watchdog from source..."
  if ! command -v go >/dev/null 2>&1; then
    log "Go toolchain missing; installing Go..."
    case "$PKG_MGR" in
      apt)    pkg_install golang-go || die "Failed to install Go" ;;
      dnf|yum) pkg_install golang || die "Failed to install Go" ;;
      apk)    pkg_install go || die "Failed to install Go" ;;
      pacman) pkg_install go || die "Failed to install Go" ;;
      brew)   pkg_install go || die "Failed to install Go" ;;
      *)      die "Please install Go 1.24+ manually to build on ${PLATFORM}" ;;
    esac
  fi

  local src_tmp
  src_tmp="$(mktemp -d)"
  trap 'rm -rf "$src_tmp"' RETURN
  local clone_url
  clone_url="$(apply_mirror "https://github.com/${REPO_OWNER}/${REPO_NAME}.git")"
  git clone --depth 1 "$clone_url" "$src_tmp/repo"
  PACK_VERSION="source-$(date -u +%Y%m%d%H%M%S)"
  local rel_dir="${MEWHUB_HOME}/releases/${PACK_VERSION}"
  mkdir -p "${rel_dir}/bin" "${rel_dir}/templates" "${rel_dir}/pricing"
  (
    cd "$src_tmp/repo/server"
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${rel_dir}/bin/mewhubd" ./cmd/mewhubd
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${rel_dir}/bin/mewhubctl" ./cmd/mewhubctl
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${rel_dir}/bin/mewhub-watchdog" ./cmd/mewhub-watchdog
  )
  cp -R "$src_tmp/repo/server/templates/." "${rel_dir}/templates/" 2>/dev/null || true
  cp -R "$src_tmp/repo/server/pricing/." "${rel_dir}/pricing/" 2>/dev/null || true
  printf '{"pack_version":"%s","pack_serial":1,"codex_version":"external"}\n' "$PACK_VERSION" > "${rel_dir}/pack.json"
  RELEASE_DIR="$rel_dir"
}

install_from_tarball() {
  local tarball="$1"
  local ver="$2"
  local rel_dir="${MEWHUB_HOME}/releases/${ver}"
  rm -rf "$rel_dir"
  mkdir -p "$rel_dir"
  tar -xzf "$tarball" -C "$rel_dir"
  chmod +x "${rel_dir}"/bin/* 2>/dev/null || true
  RELEASE_DIR="$rel_dir"
}

install_dev_toolchains() {
  if [[ "$SKIP_TOOLCHAINS" == "true" ]]; then
    log "Skipping built-in Go and Node.js toolchain installation (--skip-toolchains)."
    return 0
  fi

  local install_base go_root node_root bin_dir
  if [[ "${EUID:-$(id -u)}" -eq 0 ]]; then
    install_base="/usr/local"
    go_root="/usr/local/go"
    node_root="/usr/local/node"
    bin_dir="/usr/local/bin"
  else
    install_base="${HOME}/.local/opt"
    go_root="${HOME}/.local/opt/go"
    node_root="${HOME}/.local/opt/node"
    bin_dir="${HOME}/.local/bin"
  fi
  mkdir -p "$install_base" "$bin_dir"

  local go_os="$OS" go_arch="" node_os="$OS" node_arch=""
  case "$ARCH" in
    x86_64) go_arch="amd64"; node_arch="x64" ;;
    arm64)  go_arch="arm64"; node_arch="arm64" ;;
    *)      warn "Unsupported architecture for automatic Go/Node installation: ${ARCH}" ;;
  esac

  # Install Go if missing from PATH and /usr/local/go.
  if [[ -n "$go_arch" ]]; then
    if ! command -v go >/dev/null 2>&1 && [[ ! -x /usr/local/go/bin/go && ! -x "${go_root}/bin/go" ]]; then
      local go_url="https://go.dev/dl/go${GO_VERSION}.${go_os}-${go_arch}.tar.gz"
      local go_tar="${WORK_TMP}/go${GO_VERSION}.${go_os}-${go_arch}.tar.gz"
      local go_extract="${WORK_TMP}/go-extract"
      log "Installing Go ${GO_VERSION} (${go_os}-${go_arch}) into ${go_root}..."
      if curl -fSL --retry 3 --retry-delay 2 --connect-timeout 15 --max-time 300 --progress-bar "$go_url" -o "$go_tar"; then
        rm -rf "$go_extract"
        mkdir -p "$go_extract"
        if tar -xzf "$go_tar" -C "$go_extract" && [[ -x "${go_extract}/go/bin/go" ]]; then
          rm -rf "$go_root"
          mv "${go_extract}/go" "$go_root"
          log "Installed Go ${GO_VERSION} at ${go_root}"
        else
          warn "Failed to extract Go tarball from ${go_url}; continuing without Go."
        fi
        rm -f "$go_tar"
        rm -rf "$go_extract"
      else
        if [[ -n "$BUNDLE" ]]; then
          warn "Offline bundle mode: unable to download Go ${GO_VERSION} from ${go_url}; skipping."
        else
          warn "Failed to download Go ${GO_VERSION} from ${go_url}; skipping."
        fi
      fi
    fi

    if [[ -x "${go_root}/bin/go" ]]; then
      ln -sf "${go_root}/bin/go" "${bin_dir}/go"
      [[ -x "${go_root}/bin/gofmt" ]] && ln -sf "${go_root}/bin/gofmt" "${bin_dir}/gofmt"
    elif [[ -x /usr/local/go/bin/go ]] && ! command -v go >/dev/null 2>&1; then
      ln -sf /usr/local/go/bin/go "${bin_dir}/go"
      [[ -x /usr/local/go/bin/gofmt ]] && ln -sf /usr/local/go/bin/gofmt "${bin_dir}/gofmt"
    fi
  fi

  # Install Node.js LTS if any of node/npm/npx is missing.
  if [[ -n "$node_arch" ]]; then
    local node_missing="false"
    command -v node >/dev/null 2>&1 || node_missing="true"
    command -v npm  >/dev/null 2>&1 || node_missing="true"
    command -v npx  >/dev/null 2>&1 || node_missing="true"
    if [[ "$node_missing" == "true" ]]; then
      if [[ ! -x /usr/local/node/bin/node || ! -x /usr/local/node/bin/npm || ! -x /usr/local/node/bin/npx ]] && \
         [[ ! -x "${node_root}/bin/node" || ! -x "${node_root}/bin/npm" || ! -x "${node_root}/bin/npx" ]]; then
        local node_ext="tar.gz" tar_flag="-xzf"
        if [[ "$OS" == "linux" ]] && command -v xz >/dev/null 2>&1; then
          node_ext="tar.xz"
          tar_flag="-xJf"
        fi
        local node_url="https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-${node_os}-${node_arch}.${node_ext}"
        local node_tar="${WORK_TMP}/node-v${NODE_VERSION}-${node_os}-${node_arch}.${node_ext}"
        local node_extract="${WORK_TMP}/node-extract"
        log "Installing Node.js v${NODE_VERSION} (${node_os}-${node_arch}) into ${node_root}..."
        local downloaded="false"
        if curl -fSL --retry 3 --retry-delay 2 --connect-timeout 15 --max-time 300 --progress-bar "$node_url" -o "$node_tar"; then
          downloaded="true"
        elif [[ "$node_ext" == "tar.xz" ]]; then
          node_ext="tar.gz"
          tar_flag="-xzf"
          node_url="https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-${node_os}-${node_arch}.tar.gz"
          node_tar="${WORK_TMP}/node-v${NODE_VERSION}-${node_os}-${node_arch}.tar.gz"
          warn "Retrying Node.js download using .tar.gz fallback..."
          if curl -fSL --retry 3 --retry-delay 2 --connect-timeout 15 --max-time 300 --progress-bar "$node_url" -o "$node_tar"; then
            downloaded="true"
          fi
        fi

        if [[ "$downloaded" == "true" ]]; then
          rm -rf "$node_extract"
          mkdir -p "$node_extract"
          if tar "$tar_flag" "$node_tar" -C "$node_extract"; then
            local unpacked_dir
            unpacked_dir="$(find "$node_extract" -mindepth 1 -maxdepth 1 -type d -name 'node-v*' | head -n1)"
            if [[ -n "$unpacked_dir" && -x "${unpacked_dir}/bin/node" ]]; then
              rm -rf "$node_root"
              mv "$unpacked_dir" "$node_root"
              log "Installed Node.js v${NODE_VERSION} at ${node_root}"
            else
              warn "Extracted Node.js archive missing bin/node; skipping."
            fi
          else
            warn "Failed to extract Node.js archive from ${node_url}; skipping."
          fi
          rm -f "$node_tar"
          rm -rf "$node_extract"
        else
          if [[ -n "$BUNDLE" ]]; then
            warn "Offline bundle mode: unable to download Node.js v${NODE_VERSION} from ${node_url}; skipping."
          else
            warn "Failed to download Node.js v${NODE_VERSION} from ${node_url}; skipping."
          fi
        fi
      fi
    fi

    if [[ -x "${node_root}/bin/node" ]]; then
      ln -sf "${node_root}/bin/node" "${bin_dir}/node"
      [[ -x "${node_root}/bin/npm" ]] && ln -sf "${node_root}/bin/npm" "${bin_dir}/npm"
      [[ -x "${node_root}/bin/npx" ]] && ln -sf "${node_root}/bin/npx" "${bin_dir}/npx"
    elif [[ -x /usr/local/node/bin/node ]]; then
      command -v node >/dev/null 2>&1 || ln -sf /usr/local/node/bin/node "${bin_dir}/node"
      [[ -x /usr/local/node/bin/npm ]] && { command -v npm >/dev/null 2>&1 || ln -sf /usr/local/node/bin/npm "${bin_dir}/npm"; }
      [[ -x /usr/local/node/bin/npx ]] && { command -v npx >/dev/null 2>&1 || ln -sf /usr/local/node/bin/npx "${bin_dir}/npx"; }
    fi
  fi

  export PATH="${bin_dir}:${go_root}/bin:${node_root}/bin:/usr/local/go/bin:/usr/local/node/bin:${PATH}"
  if command -v go >/dev/null 2>&1; then
    log "Verified go: $(go version)"
  else
    warn "go is not available on PATH"
  fi
  if command -v node >/dev/null 2>&1; then
    log "Verified node: $(node -v)"
  else
    warn "node is not available on PATH"
  fi
  if command -v npm >/dev/null 2>&1; then
    log "Verified npm: $(npm -v)"
  else
    warn "npm is not available on PATH"
  fi
  if command -v npx >/dev/null 2>&1; then
    log "Verified npx: $(npx -v)"
  else
    warn "npx is not available on PATH"
  fi
}

main() {
  detect_platform
  detect_pkg_manager
  log "Detected platform: ${PLATFORM} (package manager: ${PKG_MGR})"
  log "Target MEWHUB_HOME: ${MEWHUB_HOME}"

  ensure_dependencies
  mkdir -p "${MEWHUB_HOME}/releases" "${MEWHUB_HOME}/staging" "${MEWHUB_HOME}/state" "${MEWHUB_HOME}/logs"

  WORK_TMP="$(mktemp -d)"
  trap 'rm -rf "$WORK_TMP"' EXIT

  PACK_VERSION=""
  ARTIFACT_URL=""
  ARTIFACT_SHA=""
  RELEASE_DIR=""

  if [[ -n "$BUNDLE" ]]; then
    [[ -f "$BUNDLE" ]] || die "Local bundle not found: $BUNDLE"
    log "Installing offline bundle: $BUNDLE"
    PACK_VERSION="bundle-$(compute_sha256 "$BUNDLE" | cut -c1-12)"
    install_from_tarball "$BUNDLE" "$PACK_VERSION"
  else
    case "$PLATFORM" in
      linux-x86_64|linux-arm64|darwin-arm64|darwin-x86_64)
        local manifest_url sig_url tarball_url tarball_path actual_sha expected_sha
        manifest_url="$(apply_mirror "$MANIFEST_BASE_URL")"
        sig_url="${manifest_url}.sig"
        log "Fetching WorkPack manifest from ${manifest_url}..."
        curl -fsSL --retry 3 --connect-timeout 15 "$manifest_url" -o "${WORK_TMP}/workpack-manifest.json" \
          || die "Failed to download workpack-manifest.json (try --mirror https://ghproxy.net/)"

        if [[ -n "$PINNED_PUBKEY" ]]; then
          curl -fsSL --retry 2 --connect-timeout 10 "$sig_url" -o "${WORK_TMP}/workpack-manifest.json.sig" \
            || die "Failed to download workpack-manifest.json.sig"
          verify_manifest_sig_if_configured "${WORK_TMP}/workpack-manifest.json" "${WORK_TMP}/workpack-manifest.json.sig"
        fi

        parse_manifest_fields "${WORK_TMP}/workpack-manifest.json" "$PLATFORM"
        [[ -n "$PACK_VERSION" ]] || die "Manifest missing pack_version"
        [[ -n "$ARTIFACT_URL" ]] || die "Manifest has no artifact for ${PLATFORM}"
        [[ -n "$ARTIFACT_SHA" ]] || die "Manifest missing sha256 for ${PLATFORM}"

        tarball_url="$(apply_mirror "$ARTIFACT_URL")"
        tarball_path="${WORK_TMP}/MewHub-WorkPack-${PACK_VERSION}-${PLATFORM}.tar.gz"
        log "Downloading WorkPack ${PACK_VERSION} (${PLATFORM})..."
        curl -fL --retry 3 --connect-timeout 15 "$tarball_url" -o "$tarball_path" \
          || die "Failed to download WorkPack tarball from ${tarball_url}"

        actual_sha="$(compute_sha256 "$tarball_path" | tr '[:upper:]' '[:lower:]')"
        expected_sha="$(printf '%s' "$ARTIFACT_SHA" | tr '[:upper:]' '[:lower:]')"
        if [[ "$actual_sha" != "$expected_sha" ]]; then
          die "SHA-256 mismatch! expected=${ARTIFACT_SHA} actual=${actual_sha}"
        fi
        log "Verified SHA-256: ${actual_sha}"
        install_from_tarball "$tarball_path" "$PACK_VERSION"
        ;;
      *)
        build_from_source_fallback
        ;;
    esac
  fi

  # Atomically point $MEWHUB_HOME/current -> $RELEASE_DIR
  ln -sfn "$RELEASE_DIR" "${MEWHUB_HOME}/current.tmp"
  mv -Tf "${MEWHUB_HOME}/current.tmp" "${MEWHUB_HOME}/current" 2>/dev/null || { rm -f "${MEWHUB_HOME}/current.tmp"; ln -sfn "$RELEASE_DIR" "${MEWHUB_HOME}/current"; }

  # Expose mewhubctl on PATH
  if [[ -x "${MEWHUB_HOME}/current/bin/mewhubctl" ]]; then
    if [[ "${EUID:-$(id -u)}" -eq 0 && -d /usr/local/bin ]]; then
      ln -sf "${MEWHUB_HOME}/current/bin/mewhubctl" /usr/local/bin/mewhubctl
    else
      mkdir -p "${HOME}/.local/bin"
      ln -sf "${MEWHUB_HOME}/current/bin/mewhubctl" "${HOME}/.local/bin/mewhubctl"
    fi
  fi

  install_dev_toolchains

  local ctl_bin="${MEWHUB_HOME}/current/bin/mewhubctl"
  [[ -x "$ctl_bin" ]] || die "mewhubctl binary missing in ${RELEASE_DIR}/bin"

  local ctl_args=(install --apply --home "$MEWHUB_HOME" --port "$PORT" --channel "$CHANNEL")
  [[ -n "$DOMAIN" ]] && ctl_args+=(--domain "$DOMAIN")
  [[ "$WITH_DOCKER" == "true" ]] && ctl_args+=(--with-docker)
  [[ "$NON_INTERACTIVE" == "true" ]] && ctl_args+=(--non-interactive)

  rm -rf "$WORK_TMP"
  trap - EXIT

  log "Handing off service installation and pairing card generation to mewhubctl..."
  exec "$ctl_bin" "${ctl_args[@]}"
}

main "$@"
