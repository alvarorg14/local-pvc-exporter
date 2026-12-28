# Quick Start

Get **local-pvc-exporter** running on your Kubernetes cluster in minutes.

## Prerequisites

- A Kubernetes cluster with `hostPath` or `local` PersistentVolumes
- [Helm with OCI support](https://helm.sh/docs/intro/install/) (Helm 3.8+ or Helm 4)
- [kubectl](https://kubernetes.io/docs/tasks/tools/) configured for your cluster

## Install

Container images are published to `ghcr.io/alvarorg14/local-pvc-exporter`. The Helm chart is published to `oci://ghcr.io/alvarorg14/charts/local-pvc-exporter`.

Replace `X.Y.Z` with a stable version. For revision-specific testing, see the development channel in the release guide. [Latest stable release](https://github.com/alvarorg14/local-pvc-exporter/releases/latest) · [Development builds](README.md#releases)

```bash
helm install local-pvc-exporter oci://ghcr.io/alvarorg14/charts/local-pvc-exporter \
  --version X.Y.Z \
  --namespace monitoring \
  --create-namespace
```

## Enable Prometheus Scraping

If the [Prometheus Operator](https://prometheus-operator.dev/) CRDs are installed, enable the ServiceMonitor on the existing release:

```bash
helm upgrade local-pvc-exporter oci://ghcr.io/alvarorg14/charts/local-pvc-exporter \
  --version X.Y.Z \
  --namespace monitoring \
  --reuse-values \
  --set serviceMonitor.enabled=true
```

## Verify

Confirm the DaemonSet pods are running:

```bash
kubectl rollout status -n monitoring daemonset/local-pvc-exporter --timeout=2m
kubectl get pods -n monitoring -l app.kubernetes.io/name=local-pvc-exporter
```

Port-forward the Service:

```bash
kubectl port-forward -n monitoring svc/local-pvc-exporter 8080:8080
```

In a second terminal, fetch metrics:

```bash
curl --fail --silent --show-error http://localhost:8080/metrics | grep '^local_pvc_'
```

Check exporter logs for a successful scrape:

```bash
kubectl logs -n monitoring -l app.kubernetes.io/name=local-pvc-exporter --tail=20
```

Look for `scrape complete` with `"errors":0`. Per-PVC samples appear after a successful measurement for a bound volume on the node serving the request.

## Try Some PromQL

Once Prometheus is scraping the exporter:

```promql
# PVC usage ratio
local_pvc_used_ratio{namespace="default"}

# PVCs over 80% full
local_pvc_used_ratio > 0.8

# Available space in bytes
local_pvc_available_bytes{persistentvolumeclaim="my-data"}
```

## Common Tweaks

Change the output unit or scrape interval on the existing release:

```bash
helm upgrade local-pvc-exporter oci://ghcr.io/alvarorg14/charts/local-pvc-exporter \
  --version X.Y.Z \
  --namespace monitoring \
  --reuse-values \
  --set unit=gib \
  --set scrapeInterval=2m
```

## Uninstall

```bash
helm uninstall local-pvc-exporter -n monitoring
```

## Next Steps

- Full configuration reference: [README.md](README.md#%EF%B8%8F-configuration)
- Metrics details: [README.md](README.md#-metrics)
- Troubleshooting permission errors: [README.md](README.md#-troubleshooting)
