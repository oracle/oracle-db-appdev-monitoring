#!/bin/bash
set -euo pipefail

# Build release artifacts on macOS arm64 with a working Docker daemon.
# Each selected build produces godror and go-oracledb artifacts.
#
# -c builds Linux arm64 and amd64 images and extracts their binary tarballs.
# -m builds the macOS arm64 binary tarball on the host.
# -u builds Linux arm64 and amd64 binary tarballs on Ubuntu.
#
# Example: ./build-all-macos.sh -v 2.5.2 -cmu

USAGE="Usage: $0 -v VERSION [-cmu]"
VERSION=""
drivers=(godror oracledb)
BUILD_CONTAINERS=""
BUILD_DARWIN=""
BUILD_UBUNTU=""
SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"

while getopts "v:cmu" opt; do
  case ${opt} in
    v ) VERSION=$OPTARG;;
    c ) BUILD_CONTAINERS=true;;
    m ) BUILD_DARWIN=true;;
    u ) BUILD_UBUNTU=true;;
    \? ) echo "$USAGE"; exit 1;;
  esac
done

if [[ -z "$VERSION" ]]; then
  echo "$USAGE"
  exit 1
fi

# Release driver settings come from the Makefile for each selected driver.
unset TAGS CGO_ENABLED DOCKER_TARGET

build_ubuntu() (
  local workspace="/oracle-db-appdev-monitoring"
  local container driver archives archive
  container="$(docker run --rm -d --platform linux/amd64 ubuntu:24.04 tail -f /dev/null)"
  trap 'docker stop "$container" >/dev/null' EXIT

  docker cp "${SCRIPT_DIR}/." "${container}:${workspace}"
  docker exec "$container" rm -rf "$workspace/.git"
  docker exec "$container" bash -c 'apt-get update -y &&
    apt-get -y install podman qemu-user-static golang gcc-aarch64-linux-gnu git make'

  for driver in "$@"; do
    docker exec --workdir "$workspace" "$container" make dist VERSION="$VERSION" DRIVER="$driver"
    archives="$(make --no-print-directory linux-release-archives VERSION="$VERSION" DRIVER="$driver")"
    while IFS= read -r archive; do
      docker cp "${container}:${workspace}/dist/${archive}" dist/
    done <<< "$archives"
  done
)

cd "$SCRIPT_DIR"
mkdir -p dist
rm -rf dist/*

for driver in "${drivers[@]}"; do
  if [[ -n "$BUILD_DARWIN" ]]; then
    make go-build-darwin-arm64 VERSION="$VERSION" DRIVER="$driver"
  fi

  if [[ -n "$BUILD_CONTAINERS" ]]; then
    make docker-release-artifacts VERSION="$VERSION" DRIVER="$driver"
  fi
done

if [[ -n "$BUILD_UBUNTU" ]]; then
  build_ubuntu "${drivers[@]}"
fi
