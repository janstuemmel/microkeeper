FROM docker.io/library/golang:1.27.5-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY *.go ./
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -o /microkeeper .

# The official image contains the microsandbox runtime. Keep its version equal
# to the SDK version in go.mod.
FROM ghcr.io/superradcompany/microsandbox:0.8.7
COPY --from=build /microkeeper /usr/local/bin/microkeeper
ENV MSB_HOME=/data \
    MSB_SECRET_STORE=file \
    MSB_PATH=/usr/local/bin/msb \
    MSB_LIBKRUNFW_PATH=/usr/local/lib/libkrunfw.so.5.6.1
RUN mkdir -m 700 /data
VOLUME /data
ENTRYPOINT ["microkeeper", "-config", "/etc/microkeeper/config.yaml"]
