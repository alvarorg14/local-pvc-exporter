#!/usr/bin/env bash
set -euo pipefail

bin_dir=${DOCKER_CONFIG:-"$HOME/.docker"}/cli-plugins
bash "$(dirname "$0")/install-tools.sh" "$bin_dir" buildx

# renovate: datasource=docker depName=moby/buildkit
buildkit=moby/buildkit:v0.35.2@sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c
docker buildx create --use --driver docker-container --driver-opt "image=$buildkit"
docker buildx inspect --bootstrap
