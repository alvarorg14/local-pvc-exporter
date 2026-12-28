# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS builder

ENV GOTOOLCHAIN=local

RUN apk upgrade --no-cache \
    && apk add --no-cache ca-certificates git

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
ARG TARGETOS
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/local-pvc-exporter \
    ./cmd/local-pvc-exporter

FROM gcr.io/distroless/static-debian13:nonroot

COPY --from=builder /out/local-pvc-exporter /local-pvc-exporter

USER nonroot:nonroot

EXPOSE 8080

ENTRYPOINT ["/local-pvc-exporter"]
