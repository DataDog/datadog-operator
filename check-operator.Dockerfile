ARG GO_BUILDER_IMAGE=golang:1.26.12

# Build the operator check binary
FROM ${GO_BUILDER_IMAGE} AS builder
ARG GOPROXY

WORKDIR /workspace
# Copy the Go Modules manifests
COPY go.mod go.mod
COPY go.sum go.sum
COPY go.work go.work
COPY go.work.sum go.work.sum

COPY api/go.mod api/go.mod
COPY api/go.sum api/go.sum

# cache deps before building and copying source so that we don't need to re-download as much
# and so that source changes don't invalidate our downloaded layer
RUN go mod download

# Copy the go source
COPY cmd/check-operator/ cmd/check-operator/
COPY api/ api/
COPY pkg/ pkg/

# Build
ARG LDFLAGS
ARG GOARCH
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${GOARCH} go build -a -ldflags "${LDFLAGS}" -o check-operator cmd/check-operator/main.go

FROM registry.access.redhat.com/ubi10/ubi-micro:latest
WORKDIR /
COPY --from=builder /workspace/check-operator .
USER 1001

ENTRYPOINT ["/check-operator"]
