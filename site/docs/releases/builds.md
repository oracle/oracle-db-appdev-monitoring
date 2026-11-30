---
title: Builds
sidebar_position: 3
---

The exporter builds in two variants. The thick build uses godror and requires Oracle Instant Client, which the thick container image includes. The thin build uses [go-oracledb](../configuration/go-oracledb.md) and runs without Oracle Instant Client or CGO.

Binaries:
- linux/amd64
- linux/arm64
- darwin/arm64

Container images:
- linux/amd64
- linux/arm64

### Pre-built binaries

Check the [GitHub Releases page](https://github.com/oracle/oracle-db-appdev-monitoring/releases) for the archives available for your release. Choose the archive for your operating system, architecture, and driver. For example, the Linux arm64 builds use the following names.

| Driver | Linux arm64 archive |
| --- | --- |
| Thick (godror) | `oracledb_exporter-<version>.linux-arm64.tar.gz` |
| Thin (go-oracledb) | `oracledb_exporter-thin-<version>.linux-arm64.tar.gz` |

For macOS on Apple silicon, look for `.darwin-arm64.tar.gz`. Linux archives extracted from the Oracle Linux 8 images end in `-glibc-2.28.tar.gz`. Both driver variants contain an executable named `oracledb_exporter`.

### Container images

The macOS release build produces the following per-architecture tags. Check Oracle Container Registry for the tags available for your release.

| Driver | Linux arm64 | Linux amd64 |
| --- | --- | --- |
| Thick (godror) | `<version>-arm64` | `<version>-amd64` |
| Thin (go-oracledb) | `<version>-thin-arm64` | `<version>-thin-amd64` |

For example, pull the published thick image for release 2.5.2 with the following command.

```bash
docker pull container-registry.oracle.com/database/observability-exporter:2.5.2
```

### Build both variants on macOS

Run the release script from a macOS arm64 host with Go, Make, and Docker available. Set `VERSION` to the version you want to build.

```bash
./build-all-macos.sh -v "$VERSION" -cmu
```

- `-c` builds both Linux container images for each driver and extracts their glibc 2.28 archives into `dist/`.
- `-m` builds both macOS arm64 archives into `dist/`.
- `-u` builds both Linux binary variants on Ubuntu 24.04 for arm64 and amd64 and copies the archives into `dist/`.

Choose the flags for the outputs you need. The script clears the contents of `dist/` at the start of the build.

### Build the Oracle AI Database Metrics Exporter

Follow these steps to build the metrics exporter on a Ubuntu Linux system.

#### Install build tools. 

Note that `podman` and `qemu-user-static` are only required for container builds.

```bash
sudo apt-get -y install podman qemu-user-static golang gcc-aarch64-linux-gnu
```

#### How to build metrics exporter binaries

Linux amd64:

```bash
make go-build-linux-amd64
```

Linux arm64 (requires `gcc-aarch64-linux-gnu`):

```bash
make go-build-linux-gcc-arm64
``

Darwin arm64 (requires MacOS platform compilers):

```bash
make go-build-darwin-arm64
```

For a thin archive, add `DRIVER=oracledb` to any of these targets. For example, `make go-build-linux-amd64 DRIVER=oracledb` produces `oracledb_exporter-thin-<version>.linux-amd64.tar.gz`.

#### How to build metrics exporter container images

Creates multi-arch container builds for linux/amd64 and linux/arm64:

```
make podman-build
```

### Build on Oracle Linux

To build on Oracle Linux, follow these steps.

#### 1. Install build tools

```bash
dnf install -y git golang make
```

#### 2. Clone the exporter git repository

```bash
git clone git@github.com:oracle/oracle-db-appdev-monitoring.git
```

#### 3. Build the binary

```bash
cd oracle-db-appdev-monitoring
make go-build
```

You will now have a tar.gz and binary file in the `dist/` directory, named according to your target platform.

For example, the thick Linux arm64 build produces the following files.

```
dist/
├── oracledb_exporter-<version>.linux-arm64
│   └── oracledb_exporter
└── oracledb_exporter-<version>.linux-arm64.tar.gz
```
