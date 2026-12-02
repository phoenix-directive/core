# syntax=docker/dockerfile:1

ARG ALPINE_VERSION="3.18"
ARG BASE_IMAGE="alpine:${ALPINE_VERSION}"
FROM ${BASE_IMAGE} AS base

###############################################################################
# Builder
###############################################################################

FROM base AS builder-stage-1
ARG GO_VERSION="1.25.14"
ARG GIT_COMMIT
ARG GIT_VERSION
ARG TARGETARCH
ARG GOOS=linux \
    GOARCH=$TARGETARCH
ENV GOOS=$GOOS \
    GOARCH=$GOARCH

RUN wget https://go.dev/dl/go${GO_VERSION}.linux-${GOARCH}.tar.gz &&\
    tar -C / -xvzf go${GO_VERSION}.linux-${GOARCH}.tar.gz &&\
    rm go${GO_VERSION}.linux-${GOARCH}.tar.gz
ENV PATH="$PATH:/go/bin"
ENV GOPATH="/go"
ENV CGO_ENABLED=1

# NOTE: add libusb-dev to run with LEDGER_ENABLED=true
RUN set -eux &&\
    apk update &&\
    apk add --no-cache \
    ca-certificates \
    linux-headers \
    build-base \
    cmake \
    git \
    patchelf

# install mimalloc for musl
WORKDIR ${GOPATH}/src/mimalloc
RUN set -eux &&\
    git clone --depth 1 --branch v2.0.9 \
        https://github.com/microsoft/mimalloc . &&\
    mkdir -p build &&\
    cd build &&\
    cmake .. &&\
    make -j$(nproc) &&\
    make install


# download dependencies to cache as layer
WORKDIR ${GOPATH}/src/app
COPY ledger-go ./ledger-go
COPY go.mod go.sum ./

RUN go mod download

# Use the matching, checksum-verified library from the public WasmVM release.
RUN set -eu; \
    case "$GOARCH" in \
        amd64) archive=libwasmvm_muslc.x86_64.a ;; \
        arm64) archive=libwasmvm_muslc.aarch64.a ;; \
        *) echo "Unsupported build architecture: $GOARCH" >&2; exit 1 ;; \
    esac; \
    wasmvm_version=$(go list -mod=readonly -m -f '{{.Version}}' github.com/CosmWasm/wasmvm/v2); \
    downloads="https://github.com/CosmWasm/wasmvm/releases/download/$wasmvm_version"; \
    cd /lib; \
    wget -O "$archive" "$downloads/$archive"; \
    wget -O /tmp/wasmvm-checksums.txt "$downloads/checksums.txt"; \
    checksum=$(awk -v archive="$archive" '$2 == archive { print $1 }' /tmp/wasmvm-checksums.txt); \
    test -n "$checksum"; \
    printf '%s  %s\n' "$checksum" "$archive" | sha256sum -c -; \
    rm /tmp/wasmvm-checksums.txt

###############################################################################

FROM builder-stage-1 as builder-stage-2

# Build app binary from the mounted source tree.
RUN --mount=type=bind,target=/source \
    --mount=type=cache,target=/root/.cache/go-build \
    go -C /source install \
        -mod=readonly \
        -tags "netgo,muslc" \
        -ldflags " \
            -w -s -linkmode=external -extldflags \
            '-L/go/src/mimalloc/build -lmimalloc -Wl,-z,muldefs -static-pie -z noexecstack' \
            -X github.com/cosmos/cosmos-sdk/version.Name='terrad' \
            -X github.com/cosmos/cosmos-sdk/version.AppName='terrad' \
            -X github.com/cosmos/cosmos-sdk/version.Version=${GIT_VERSION} \
            -X github.com/cosmos/cosmos-sdk/version.Commit=${GIT_COMMIT} \
            -X github.com/cosmos/cosmos-sdk/version.BuildTags='netgo,muslc' \
        " \
        -buildmode=pie \
        -trimpath \
        ./cmd/terrad

# Strip the RPATH/RUNPATH baked in by the external linker so the released
# binary does not try to load libraries from build-time paths
RUN patchelf --remove-rpath /go/bin/terrad

FROM scratch AS release-binary
COPY --from=builder-stage-2 /go/bin/terrad /terrad

################################################################################

FROM alpine:${ALPINE_VERSION} as terra-core

COPY --from=builder-stage-2 /go/bin/terrad /usr/local/bin/terrad

RUN addgroup -g 1000 terra && \
    adduser -u 1000 -G terra -D -h /app terra

WORKDIR /app

CMD ["terrad", "--home", "/app", "start"]
