#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../.."

usage() {
    echo "Usage: $0 [--published VERSION [PREVIOUS_STABLE_VERSION] | --monitoring VERSION]" >&2
    exit 2
}
mode=${1:-lifecycle}
case $mode in
    lifecycle) (( $# == 0 )) || usage ;;
    --published) (( $# == 2 || $# == 3 )) || usage ;;
    --monitoring) (( $# == 2 )) || usage ;;
    *) usage ;;
esac
export INTEGRATION_PUBLISHED_VERSION=${2:-}
export INTEGRATION_PREVIOUS_VERSION=${3:-}
for version in "$INTEGRATION_PUBLISHED_VERSION" "$INTEGRATION_PREVIOUS_VERSION"; do
    if [[ -n $version && ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.-]+)?$ ]]; then
        echo "Expected an exact chart version, got $version" >&2
        exit 2
    fi
done
if (( $# >= 2 )) && [[ -z $INTEGRATION_PUBLISHED_VERSION ]]; then
    usage
fi
if [[ $mode == --monitoring ]]; then
    for tool in prometheus promtool python3; do
        command -v "$tool" >/dev/null || { echo "Monitoring smoke requires $tool on PATH" >&2; exit 1; }
    done
fi

for tool in docker go helm kind kubectl; do
    if ! command -v "$tool" >/dev/null; then
        echo "Integration tests require $tool on PATH" >&2
        exit 1
    fi
done
docker info --format 'Docker server {{.ServerVersion}}'

work_dir=$(mktemp -d)
cluster="pvc-exporter-${work_dir##*.}"
cluster=${cluster,,}
image="local-pvc-exporter-integration:$cluster"
namespace=pvc-integration
release=pvc-exporter
export KUBECONFIG="$work_dir/kubeconfig"
export KIND_EXPERIMENTAL_PROVIDER=docker
export INTEGRATION_WORKER="$cluster-worker"
export INTEGRATION_CONTROL_PLANE="$cluster-control-plane"

diagnostics() {
    local output=$1
    local -a kubectl=(kubectl --request-timeout=10s)
    mkdir -p "$output"
    if [[ -s $KUBECONFIG ]]; then
        "${kubectl[@]}" get nodes,pods,daemonsets,pvc,pv,storageclasses -A -o wide >"$output/resources.txt" 2>&1 || true
        "${kubectl[@]}" get events -A --sort-by=.metadata.creationTimestamp >"$output/events.txt" 2>&1 || true
        "${kubectl[@]}" -n "$namespace" describe pods,daemonsets,pvc,pv >"$output/describe.txt" 2>&1 || true
        "${kubectl[@]}" -n "$namespace" logs -l "app.kubernetes.io/instance=$release" \
            --all-containers --prefix --tail=-1 >"$output/exporter.log" 2>&1 || true
        "${kubectl[@]}" -n "$namespace" logs -l "app.kubernetes.io/instance=$release" \
            --all-containers --prefix --tail=-1 --previous >"$output/exporter-previous.log" 2>&1 || true
    fi
    kind export logs --name "$cluster" "$output/kind" >"$output/kind-export.log" 2>&1 || true
    echo "Integration diagnostics: $output" >&2
}

cleanup() {
    local status=$?
    trap - EXIT
    if (( status != 0 )); then
        local output=${INTEGRATION_ARTIFACTS_DIR:-}
        if [[ -z $output ]]; then
            output=$(mktemp -d "${TMPDIR:-/tmp}/local-pvc-integration-logs.XXXXXX")
        fi
        if ! diagnostics "$output"; then
            echo "Could not collect integration diagnostics" >&2
        fi
    fi
    if ! kind delete cluster --name "$cluster"; then
        echo "Could not delete the Kind cluster $cluster" >&2
        status=1
    fi
    if docker image inspect "$image" >/dev/null 2>&1; then
        docker image rm "$image" || status=1
    fi
    rm -rf "$work_dir"
    exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# Retain a partially created cluster until the EXIT trap gathers its logs.
kind create cluster --name "$cluster" --config tests/integration/kind-config.yaml \
    --kubeconfig "$KUBECONFIG" --wait 3m --retain
if [[ -z $INTEGRATION_PUBLISHED_VERSION ]]; then
    docker build --build-arg VERSION=integration -t "$image" .
    kind load docker-image "$image" --name "$cluster"
else
    export INTEGRATION_CHART_DIR="$work_dir"
    chart=oci://ghcr.io/alvarorg14/charts/local-pvc-exporter
    helm pull "$chart" --version "$INTEGRATION_PUBLISHED_VERSION" --destination "$work_dir"
    if [[ -n $INTEGRATION_PREVIOUS_VERSION ]]; then
        helm pull "$chart" --version "$INTEGRATION_PREVIOUS_VERSION" --destination "$work_dir"
    fi
fi

# Both Node objects match the first local affinity expression. Only the worker
# matches the second. The hostPath and both local paths exist on both nodes.
kubectl label node "$INTEGRATION_WORKER" storage.integration/enabled=yes storage.integration/zone=worker
kubectl label node "$INTEGRATION_CONTROL_PLANE" storage.integration/enabled=yes storage.integration/zone=control
for node in "$INTEGRATION_WORKER" "$INTEGRATION_CONTROL_PLANE"; do
    docker exec "$node" mkdir -p /var/local/local-pvc-exporter-integration/{hostpath,local,local-control}
done
docker exec "$INTEGRATION_WORKER" mkdir -p /var/local/local-pvc-exporter-integration/legacy
# Give the legacy PVC a distinct filesystem on the same worker as the shared pair.
docker exec "$INTEGRATION_WORKER" mount -t tmpfs -o size=32m tmpfs /var/local/local-pvc-exporter-integration/legacy

if [[ $mode == --monitoring ]]; then
    python3 tests/integration/prometheus_smoke.py
    exit
fi
if [[ $mode == --published ]]; then
    go test -tags=integration -count=1 -timeout=8m -v -run '^TestPublishedReadiness$' ./tests/integration
    exit
fi

helm install "$release" charts/local-pvc-exporter --namespace "$namespace" --create-namespace \
    --set-string fullnameOverride="$release" \
    --set-string image.repository="${image%:*}" --set-string image.tag="${image##*:}" \
    --set-string image.pullPolicy=Never --set-string scrapeInterval=2s --set-string duTimeout=15s
kubectl -n "$namespace" rollout status "daemonset/$release" --timeout=3m
ready=$(kubectl -n "$namespace" get "daemonset/$release" -o 'jsonpath={.status.numberReady}')
if [[ $ready != 2 ]]; then
    echo "Expected two ready exporter pods, got $ready" >&2
    exit 1
fi

go test -tags=integration -count=1 -timeout=10m -v ./tests/integration
