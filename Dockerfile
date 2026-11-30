ARG BASE_IMAGE
FROM ${BASE_IMAGE:-ghcr.io/oracle/oraclelinux:8-slim} AS build

ARG GOOS
ENV GOOS=${GOOS:-linux}

ARG GOARCH
ENV GOARCH=${GOARCH:-amd64}

ARG TAGS
ENV TAGS=${TAGS:-godror}

ARG CGO_ENABLED
ENV CGO_ENABLED=${CGO_ENABLED:-1}

ARG GO_VERSION=1.27.4
ENV GO_VERSION=${GO_VERSION}

RUN microdnf upgrade --refresh --best -y && \
    microdnf install --best -y wget gzip gcc jq && \
    microdnf clean all && \
    go_tarball="go${GO_VERSION}.${GOOS}-${GOARCH}.tar.gz" && \
    wget -q "https://go.dev/dl/${go_tarball}" && \
    go_checksum="$(wget -qO- 'https://go.dev/dl/?mode=json&include=all' | jq -r --arg version "go${GO_VERSION}" --arg os "${GOOS}" --arg arch "${GOARCH}" '.[] | select(.version == $version) | .files[] | select(.os == $os and .arch == $arch) | .sha256' | head -n 1)" && \
    test -n "${go_checksum}" && test "${go_checksum}" != "null" && \
    printf '%s  %s\n' "${go_checksum}" "${go_tarball}" | sha256sum -c - && \
    rm -rf /usr/local/go && \
    tar -C /usr/local -xzf "${go_tarball}" && \
    rm "${go_tarball}"

ENV PATH=$PATH:/usr/local/go/bin

WORKDIR /go/src/oracledb_exporter
COPY . .
RUN go mod download

ARG VERSION
ENV VERSION=${VERSION:-2.5.3}

RUN CGO_ENABLED=${CGO_ENABLED} GOOS=${GOOS} GOARCH=${GOARCH} go build --tags=${TAGS} -v -ldflags "-X main.Version=${VERSION} -s -w"

FROM ${BASE_IMAGE:-ghcr.io/oracle/oraclelinux:8-slim} AS exporter-godror
LABEL org.opencontainers.image.authors="Oracle America, Inc."
LABEL org.opencontainers.image.description="Oracle AI Database Observability Exporter"

ARG VERSION
ENV VERSION=${VERSION:-2.5.3}
ENV DEBIAN_FRONTEND=noninteractive

ARG GOARCH
ENV GOARCH=${GOARCH:-amd64}

RUN microdnf upgrade --refresh --best -y && \
    microdnf install --best --setopt=install_weak_deps=0 -y oracle-instantclient-release-26ai-el8 && \
    microdnf install --best -y oracle-instantclient-basic glibc && \
    microdnf upgrade --best -y && \
    if rpm -q --quiet platform-python-setuptools; then rpm -e --nodeps platform-python-setuptools; fi && \
    microdnf clean all

ENV LD_LIBRARY_PATH=/usr/lib/oracle/23/client64/lib
ENV PATH=$PATH:/usr/lib/oracle/23/client64/bin

COPY --from=build /go/src/oracledb_exporter/oracle-db-appdev-monitoring /oracledb_exporter
COPY ./default-metrics.toml /default-metrics.toml

# Oracle Client looks up the OS user during OCIServerAttach; ensure UID 1000 has an entry.
RUN echo 'exporter:x:1000:1000:exporter:/:/sbin/nologin' >> /etc/passwd && \
    echo 'exporter:x:1000:' >> /etc/group

# create the mount point for alert log exports (default location)
RUN mkdir /log && chown 1000:1000 /log
RUN mkdir /wallet && chown 1000:1000 /wallet

EXPOSE 9161

USER 1000

ENTRYPOINT ["/oracledb_exporter"]

FROM ${BASE_IMAGE:-ghcr.io/oracle/oraclelinux:8-slim} AS exporter-goora

RUN microdnf upgrade --refresh --best -y && \
    microdnf clean all

COPY --from=build /go/src/oracledb_exporter/oracle-db-appdev-monitoring /oracledb_exporter
COPY ./default-metrics.toml /default-metrics.toml

# create the mount point for alert log exports (default location)
RUN mkdir /log && chown 1000:1000 /log
RUN mkdir /wallet && chown 1000:1000 /wallet

EXPOSE 9161

USER 1000

ENTRYPOINT ["/oracledb_exporter"]

# Shares the no-Instant-Client runtime with go-ora. Build with TAGS=oracledb and CGO_ENABLED=0.
FROM exporter-goora AS exporter-oracledb
