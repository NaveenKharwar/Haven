#!/usr/bin/env bash
# Haven Test Harness
# Customizable, lightweight, homelab-safe test runner.
# Usage: ./scripts/test-haven.sh [profile] [options]
# Profiles:
#   fast      (default) Run go vet, go test, tsc, and test-get.sh (0 MB VM RAM)
#   hosting   Run focused hosting Go tests with stubs (0 MB VM RAM)
#   sandbox   Run Haven locally with isolated temporary data dir and port
#   vm        Run Haven in an isolated, disposable OrbStack Linux VM
#   status    Show test VM and local sandbox status
#   down      Stop or remove the disposable test VM and local sandboxes

set -euo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

# Load local test configuration if present
if [ -f "$ROOT_DIR/.env.test.local" ]; then
  # shellcheck source=/dev/null
  set -a
  source "$ROOT_DIR/.env.test.local"
  set +a
fi

# Default configuration
HAVEN_TEST_VM_NAME="${HAVEN_TEST_VM_NAME:-haven-test}"
HAVEN_TEST_VM_DISTRO="${HAVEN_TEST_VM_DISTRO:-ubuntu:noble}"
HAVEN_TEST_AUTO_CLEANUP="${HAVEN_TEST_AUTO_CLEANUP:-keep}"
HAVEN_TEST_SSH_ENABLE="${HAVEN_TEST_SSH_ENABLE:-1}"
HAVEN_TEST_HOSTING="${HAVEN_TEST_HOSTING:-0}"
HAVEN_TEST_E2E="${HAVEN_TEST_E2E:-0}"
HAVEN_TEST_PORT="${HAVEN_TEST_PORT:-18484}"
HAVEN_TEST_DATA_DIR="${HAVEN_TEST_DATA_DIR:-}"
HAVEN_TEST_GO_FLAGS="${HAVEN_TEST_GO_FLAGS:-}"
HAVEN_TEST_SKIP_TSC="${HAVEN_TEST_SKIP_TSC:-0}"
REBUILD_WEB=0
FORCE_DELETE=0

say()  { printf '\033[1;34m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33m!!\033[0m %s\n' "$*"; }
die()  { printf '\033[1;31mError:\033[0m %s\n' "$*" >&2; exit 1; }

PROFILE="${1:-fast}"
if [ $# -gt 0 ]; then
  shift
fi

# Parse options
while [ $# -gt 0 ]; do
  case "$1" in
    --vm)
      HAVEN_TEST_VM_NAME="$2"
      shift 2
      ;;
    --distro)
      HAVEN_TEST_VM_DISTRO="$2"
      shift 2
      ;;
    --port)
      HAVEN_TEST_PORT="$2"
      shift 2
      ;;
    --data)
      HAVEN_TEST_DATA_DIR="$2"
      shift 2
      ;;
    --cleanup)
      HAVEN_TEST_AUTO_CLEANUP="$2"
      shift 2
      ;;
    --hosting)
      HAVEN_TEST_HOSTING=1
      shift
      ;;
    --no-hosting)
      HAVEN_TEST_HOSTING=0
      shift
      ;;
    --e2e)
      HAVEN_TEST_E2E=1
      shift
      ;;
    --ssh)
      HAVEN_TEST_SSH_ENABLE=1
      shift
      ;;
    --no-ssh)
      HAVEN_TEST_SSH_ENABLE=0
      shift
      ;;
    --rebuild-web)
      REBUILD_WEB=1
      shift
      ;;
    --skip-tsc)
      HAVEN_TEST_SKIP_TSC=1
      shift
      ;;
    --delete)
      FORCE_DELETE=1
      shift
      ;;
    -h|--help)
      echo "Haven Test Runner"
      echo "Usage: $0 [fast|hosting|sandbox|vm|status|down] [options]"
      echo ""
      echo "Profiles:"
      echo "  fast         (default) Run go vet, go test, tsc, and test-get.sh (0 VM RAM)"
      echo "  hosting      Run focused hosting unit/stub tests (0 VM RAM)"
      echo "  sandbox      Run Haven locally on 127.0.0.1:<port> with isolated data"
      echo "  vm           Run Haven inside a disposable OrbStack Linux VM"
      echo "  status       Show current test VM and sandbox processes"
      echo "  down         Stop or delete test VM and kill leftover sandbox processes"
      echo ""
      echo "Options:"
      echo "  --vm <name>            OrbStack VM name (must start with haven-test, default: haven-test)"
      echo "  --distro <spec>        Linux distro (default: ubuntu:noble)"
      echo "  --port <port>          Local sandbox port (default: 18484)"
      echo "  --data <dir>           Local sandbox data directory (default: temp dir in /tmp)"
      echo "  --cleanup <policy>     VM cleanup policy: keep, stop, delete"
      echo "  --hosting              Enable HAVEN_HOSTING_EXPERIMENTAL=1"
      echo "  --e2e                  Run full e2e suite inside VM"
      echo "  --ssh / --no-ssh       Enable/disable sshd inside VM (default: enabled)"
      echo "  --rebuild-web          Force web build when packaging VM binary"
      echo "  --skip-tsc             Skip TypeScript check in fast profile"
      echo "  --delete               In 'down' profile, delete VM instead of stopping it"
      exit 0
      ;;
    *)
      die "Unknown option: $1 (run $0 --help for options)"
      ;;
  esac
done

# Safety verification
verify_vm_name_safety() {
  if [[ "$HAVEN_TEST_VM_NAME" != haven-test* ]]; then
    die "Safety check failed: VM name '$HAVEN_TEST_VM_NAME' must start with 'haven-test' to avoid touching other environments."
  fi
}

run_fast() {
  say "Running fast profile (0 MB VM memory)..."
  say "Validating shell scripts"
  bash -n get.sh install.sh uninstall.sh scripts/test-get.sh scripts/e2e.sh scripts/test-haven.sh

  say "Running installer mock test"
  bash scripts/test-get.sh

  if [ "$HAVEN_TEST_SKIP_TSC" -eq 0 ]; then
    say "Checking TypeScript types in web/"
    (cd web && npx tsc --noEmit -p .)
  fi

  say "Running Go vet"
  go vet ./...

  say "Running Go tests"
  # shellcheck disable=SC2086
  go test $HAVEN_TEST_GO_FLAGS ./...

  say "Fast profile passed!"
}

run_hosting() {
  say "Running hosting unit and stub tests..."
  # shellcheck disable=SC2086
  go test -v -run 'TestHosting|TestCoolify|TestCloudflare' $HAVEN_TEST_GO_FLAGS ./...
  say "Hosting tests passed!"
}

run_sandbox() {
  if [ "$HAVEN_TEST_DATA_DIR" = "/opt/haven" ]; then
    die "Safety check failed: sandbox profile cannot use /opt/haven. Specify a temp directory."
  fi

  TEMP_DATA=0
  if [ -z "$HAVEN_TEST_DATA_DIR" ]; then
    HAVEN_TEST_DATA_DIR="$(mktemp -d "/tmp/haven-sandbox-XXXXXX")"
    TEMP_DATA=1
  fi
  mkdir -p "$HAVEN_TEST_DATA_DIR"

  say "Starting local Haven test server on http://127.0.0.1:$HAVEN_TEST_PORT"
  say "Data directory: $HAVEN_TEST_DATA_DIR"
  if [ "$HAVEN_TEST_HOSTING" -eq 1 ]; then
    export HAVEN_HOSTING_EXPERIMENTAL=1
    say "Experimental hosting enabled"
  fi

  cleanup_sandbox() {
    echo ""
    say "Stopping local Haven sandbox..."
    if [ "$TEMP_DATA" -eq 1 ]; then
      rm -rf "$HAVEN_TEST_DATA_DIR"
      say "Removed temporary data directory $HAVEN_TEST_DATA_DIR"
    fi
  }
  trap cleanup_sandbox EXIT INT TERM

  go run . --addr "127.0.0.1:$HAVEN_TEST_PORT" --data "$HAVEN_TEST_DATA_DIR"
}

run_vm() {
  verify_vm_name_safety
  if ! command -v orb >/dev/null 2>&1; then
    die "OrbStack command 'orb' not found. Make sure OrbStack is installed and running."
  fi

  say "Target test VM: $HAVEN_TEST_VM_NAME ($HAVEN_TEST_VM_DISTRO)"

  # Ensure VM exists
  if ! orb list -q 2>/dev/null | grep -qx "$HAVEN_TEST_VM_NAME"; then
    say "Creating new isolated OrbStack machine: $HAVEN_TEST_VM_NAME"
    orb create "$HAVEN_TEST_VM_DISTRO" "$HAVEN_TEST_VM_NAME"
  else
    say "Using existing OrbStack machine: $HAVEN_TEST_VM_NAME"
    orb start "$HAVEN_TEST_VM_NAME" >/dev/null 2>&1 || true
  fi

  # Prepare prerequisites in VM
  say "Configuring VM prerequisites (Docker, systemd, curl)"
  orb -m "$HAVEN_TEST_VM_NAME" bash -c '
    set -e
    if ! command -v docker >/dev/null 2>&1; then
      echo "==> Installing Docker in VM..."
      curl -fsSL https://get.docker.com | sh
    fi
    sudo systemctl enable --now docker >/dev/null 2>&1 || true
  '

  if [ "$HAVEN_TEST_SSH_ENABLE" -eq 1 ]; then
    orb -m "$HAVEN_TEST_VM_NAME" bash -c '
      set -e
      if ! dpkg -s openssh-server >/dev/null 2>&1; then
        echo "==> Installing OpenSSH server in VM..."
        sudo apt-get update -qq && sudo apt-get install -y -qq openssh-server
      fi
      sudo systemctl enable --now ssh >/dev/null 2>&1 || true
    '
  fi

  # Build linux/arm64 binary locally
  say "Cross-compiling haven-linux-arm64..."
  if [ ! -d "web/dist" ] || [ "$REBUILD_WEB" -eq 1 ]; then
    say "Building web UI assets (manual request or missing dist/)"
    (cd web && npm ci --no-fund --no-audit && npm run build)
  fi

  PKG_DIR="$(mktemp -d "/tmp/haven-pkg-XXXXXX")"
  CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath \
    -ldflags "-s -w -X main.Version=0.1.0-test" \
    -o "$PKG_DIR/haven-linux-arm64" .
  cp install.sh uninstall.sh scripts/e2e.sh "$PKG_DIR/"
  chmod +x "$PKG_DIR/"*.sh

  # Copy package into VM and install
  say "Deploying to VM $HAVEN_TEST_VM_NAME..."
  orb -m "$HAVEN_TEST_VM_NAME" mkdir -p /tmp/haven-install
  # Use rsync or tar over orb
  tar -C "$PKG_DIR" -cf - . | orb -m "$HAVEN_TEST_VM_NAME" tar -C /tmp/haven-install -xf -
  rm -rf "$PKG_DIR"

  say "Running install.sh inside VM..."
  orb -m "$HAVEN_TEST_VM_NAME" bash -c '
    set -e
    cd /tmp/haven-install
    sudo ./install.sh
  '

  if [ "$HAVEN_TEST_HOSTING" -eq 1 ]; then
    say "Enabling experimental hosting in VM..."
    orb -m "$HAVEN_TEST_VM_NAME" sudo haven hosting enable || true
  fi

  if [ "$HAVEN_TEST_E2E" -eq 1 ]; then
    say "Running e2e test suite inside VM..."
    orb -m "$HAVEN_TEST_VM_NAME" bash -c '
      set -e
      cd /tmp/haven-install
      sudo bash e2e.sh
    '
    say "E2E tests in VM completed successfully!"
  fi

  # Lifecycle policy
  case "$HAVEN_TEST_AUTO_CLEANUP" in
    stop)
      say "Stopping VM $HAVEN_TEST_VM_NAME to reclaim host RAM..."
      orb stop "$HAVEN_TEST_VM_NAME"
      ;;
    delete)
      say "Deleting disposable VM $HAVEN_TEST_VM_NAME..."
      orb delete -f "$HAVEN_TEST_VM_NAME"
      ;;
    keep|*)
      say "VM $HAVEN_TEST_VM_NAME left running for inspection."
      say "Access via: orb -m $HAVEN_TEST_VM_NAME"
      say "Stop when finished: ./scripts/test-haven.sh down"
      ;;
  esac
}

run_status() {
  say "=== Haven Test Environment Status ==="
  echo "Local sandbox processes:"
  ps aux | grep "[h]aven.*--addr" || echo "  (none)"
  echo ""
  if command -v orb >/dev/null 2>&1; then
    echo "OrbStack machines:"
    orb list 2>/dev/null || echo "  OrbStack not running"
  else
    echo "OrbStack: not installed"
  fi
  echo ""
  if command -v colima >/dev/null 2>&1; then
    echo "Colima status:"
    colima list 2>/dev/null || echo "  Colima stopped or not running"
  fi
}

run_down() {
  verify_vm_name_safety
  say "Stopping test environments..."

  # Stop local sandboxes
  PIDS="$(ps aux | grep "[h]aven.*--addr.*18484" | awk '{print $2}' || true)"
  if [ -n "$PIDS" ]; then
    say "Stopping local sandbox processes (PID: $PIDS)..."
    kill $PIDS 2>/dev/null || true
  fi

  # Stop/delete VM
  if command -v orb >/dev/null 2>&1; then
    if orb list -q 2>/dev/null | grep -qx "$HAVEN_TEST_VM_NAME"; then
      if [ "$FORCE_DELETE" -eq 1 ] || [ "$HAVEN_TEST_AUTO_CLEANUP" = "delete" ]; then
        say "Deleting OrbStack VM: $HAVEN_TEST_VM_NAME"
        orb delete -f "$HAVEN_TEST_VM_NAME"
      else
        say "Stopping OrbStack VM: $HAVEN_TEST_VM_NAME"
        orb stop "$HAVEN_TEST_VM_NAME" || true
      fi
    else
      say "No OrbStack VM named '$HAVEN_TEST_VM_NAME' running."
    fi
  fi
  say "Teardown complete. Zero lingering memory."
}

case "$PROFILE" in
  fast)
    run_fast
    ;;
  hosting)
    run_hosting
    ;;
  sandbox)
    run_sandbox
    ;;
  vm)
    run_vm
    ;;
  status)
    run_status
    ;;
  down)
    run_down
    ;;
  *)
    die "Unknown profile: $PROFILE (choose: fast, hosting, sandbox, vm, status, down)"
    ;;
esac
