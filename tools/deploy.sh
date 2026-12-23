#!/bin/bash
# Installs kennel, built from this checkout, on this machine and on every other machine in
# KENNEL_HOSTS, cross-compiled for each one's OS and CPU, then rsyncs the untracked local files
# to each machine's checkout. Settings come from .env in the main checkout; CLAUDE.local.md
# documents them. `deploy.sh --self-test` checks the platform mapping and exits.
set -euo pipefail

# goplatform turns `uname -sm` output into GOOS/GOARCH.
goplatform() {
  local os arch
  case $1 in Linux) os=linux ;; Darwin) os=darwin ;; *) return 1 ;; esac
  case $2 in x86_64 | amd64) arch=amd64 ;; arm64 | aarch64) arch=arm64 ;; *) return 1 ;; esac
  echo "$os $arch"
}

if [ "${1-}" = --self-test ]; then
  [ "$(goplatform Linux x86_64)" = "linux amd64" ] &&
    [ "$(goplatform Darwin arm64)" = "darwin arm64" ] &&
    [ "$(goplatform Linux aarch64)" = "linux arm64" ] &&
    ! goplatform FreeBSD amd64 >/dev/null &&
    ! goplatform Linux riscv64 >/dev/null && echo "self-test ok" && exit 0
  echo "self-test FAILED" >&2
  exit 1
fi

here=$(cd "$(dirname "$0")/.." && pwd)
common=$(git -C "$here" rev-parse --path-format=absolute --git-common-dir)
main=${common%/.git}
if [ ! -f "$main/.env" ]; then
  echo "deploy: $main/.env is missing; CLAUDE.local.md lists what it holds" >&2
  exit 1
fi
set -a
. "$main/.env"
set +a
: "${KENNEL_HOSTS:?deploy: .env sets no KENNEL_HOSTS, see CLAUDE.local.md}"
: "${KENNEL_CHECKOUT:?deploy: .env sets no KENNEL_CHECKOUT, see CLAUDE.local.md}"
local_files=(.env CLAUDE.local.md)

self=$(hostname -s)
if [[ " $KENNEL_HOSTS " != *" $self="* ]]; then
  echo "deploy: this machine ($self) is not in KENNEL_HOSTS" >&2
  exit 1
fi
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT

go -C "$here" install .
echo "$self: installed $(go env GOPATH)/bin/kennel ($(go env GOOS)/$(go env GOARCH))"

failed=0
for entry in $KENNEL_HOSTS; do
  name=${entry%%=*}
  target=${entry#*=}
  [ "$name" = "$self" ] && continue
  if ! uname_sm=$(ssh -o BatchMode=yes -o ConnectTimeout=10 "$target" uname -sm); then
    echo "$name: FAIL ssh $target" >&2
    failed=1
    continue
  fi
  if ! platform=$(goplatform $uname_sm); then
    echo "$name: FAIL no Go platform for '$uname_sm'" >&2
    failed=1
    continue
  fi
  read -r goos goarch <<<"$platform"
  bin=$out/kennel-$name
  if ! CGO_ENABLED=0 GOOS=$goos GOARCH=$goarch go -C "$here" build -o "$bin" .; then
    echo "$name: FAIL build for $goos/$goarch" >&2
    failed=1
    continue
  fi
  want=$({ sha256sum "$bin" 2>/dev/null || shasum -a 256 "$bin"; } | cut -d' ' -f1)
  # Upload beside the old binary, run it once, then rename, so the old kennel stays until the
  # new one has run there and a running kennel is never half-written.
  swap='~/go/bin/.kennel.new harness compat >/dev/null && mv ~/go/bin/.kennel.new ~/go/bin/kennel && { sha256sum ~/go/bin/kennel 2>/dev/null || shasum -a 256 ~/go/bin/kennel; }'
  got=""
  if ssh -o BatchMode=yes "$target" 'mkdir -p ~/go/bin' && scp -q "$bin" "$target:go/bin/.kennel.new"; then
    got=$(ssh -o BatchMode=yes "$target" "$swap" | cut -d' ' -f1) || got=""
  fi
  if [ "$got" != "$want" ]; then
    echo "$name: FAIL install over ssh $target (checksum '$got', want '$want')" >&2
    failed=1
    continue
  fi
  echo "$name: installed ~/go/bin/kennel ($goos/$goarch, sha256 ${want:0:12})"
  for f in "${local_files[@]}"; do
    [ -f "$main/$f" ] || continue
    # -u keeps a copy that is newer on the other machine.
    if rsync -t -u "$main/$f" "$target:$KENNEL_CHECKOUT/$f"; then
      echo "$name: synced $f"
    else
      echo "$name: FAIL rsync $f to $target:$KENNEL_CHECKOUT" >&2
      failed=1
    fi
  done
done
exit $failed
