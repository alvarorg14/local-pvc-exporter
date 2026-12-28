#!/usr/bin/env bash
# Install the pinned Linux AMD64 tools used by the GitHub-hosted runners.
set -euo pipefail

destination=$1
shift
mkdir -p "$destination"
destination=$(cd "$destination" && pwd)

download() {
  curl --fail --silent --show-error --location --retry 3 --max-time 120 \
    --proto '=https' --proto-redir '=https' "$1" --output "$2"
}

install_release() (
  url=$1
  asset=$2
  checksums=$3
  tool=$4
  member=${5:-}
  temp=$(mktemp -d)
  trap 'rm -rf -- "$temp"' EXIT
  cd "$temp"

  if [[ "$checksums" == https://api.github.com/* ]]; then
    # Some tools publish asset digests in the GitHub release API.
    download "$checksums" release.json
    jq -er --arg asset "$asset" '
      .assets[] | select(.name == $asset) | .digest |
      select(test("^sha256:[a-f0-9]{64}$")) | sub("^sha256:"; "")
    ' release.json > checksums.txt
  else
    download "$url/$checksums" checksums.txt
  fi
  download "$url/$asset" "$asset"
  # Upstreams publish either a single bare digest or a list of named digests.
  awk -v asset="$asset" 'NF == 1 || $2 == asset || $2 == "*" asset {print $1 "  " asset}' \
    checksums.txt > SHA256SUMS
  sha256sum --check --strict SHA256SUMS

  if [[ -n "$member" ]]; then
    tar -xzf "$asset" -- "$member"
    install -m 0755 "$member" "$destination/$tool"
  else
    install -m 0755 "$asset" "$destination/$tool"
  fi
)

for tool in "$@"; do
  case "$tool" in
    actionlint)
      # renovate: datasource=github-releases depName=rhysd/actionlint
      version=v1.7.12
      install_release "https://github.com/rhysd/actionlint/releases/download/$version" \
        "actionlint_${version#v}_linux_amd64.tar.gz" "actionlint_${version#v}_checksums.txt" "$tool" actionlint
      ;;
    buildx)
      # renovate: datasource=github-releases depName=docker/buildx
      version=v0.39.1
      install_release "https://github.com/docker/buildx/releases/download/$version" \
        "buildx-$version.linux-amd64" checksums.txt docker-buildx
      ;;
    golangci-lint)
      # renovate: datasource=github-releases depName=golangci/golangci-lint
      version=v2.16.0
      archive="golangci-lint-${version#v}-linux-amd64"
      install_release "https://github.com/golangci/golangci-lint/releases/download/$version" \
        "$archive.tar.gz" "golangci-lint-${version#v}-checksums.txt" "$tool" "$archive/golangci-lint"
      ;;
    goreleaser)
      # renovate: datasource=github-releases depName=goreleaser/goreleaser
      version=v2.20.7
      install_release "https://github.com/goreleaser/goreleaser/releases/download/$version" \
        goreleaser_Linux_x86_64.tar.gz checksums.txt "$tool" goreleaser
      ;;
    govulncheck)
      # renovate: datasource=go depName=golang.org/x/vuln
      version=v1.11.0
      GOBIN="$destination" go install "golang.org/x/vuln/cmd/govulncheck@$version"
      ;;
    helm)
      # renovate: datasource=github-releases depName=helm/helm
      version=v4.3.3
      asset="helm-$version-linux-amd64.tar.gz"
      install_release https://get.helm.sh "$asset" "$asset.sha256sum" "$tool" linux-amd64/helm
      ;;
    kind)
      # renovate: datasource=github-releases depName=kubernetes-sigs/kind
      version=v0.33.0
      install_release "https://github.com/kubernetes-sigs/kind/releases/download/$version" \
        kind-linux-amd64 kind-linux-amd64.sha256sum "$tool"
      ;;
    kubectl)
      # renovate: datasource=github-releases depName=kubernetes/kubernetes
      version=v1.35.0
      install_release "https://dl.k8s.io/release/$version/bin/linux/amd64" kubectl kubectl.sha256 "$tool"
      ;;
    promtool)
      # renovate: datasource=github-releases depName=prometheus/prometheus
      version=v3.17.0
      archive="prometheus-${version#v}.linux-amd64"
      install_release "https://github.com/prometheus/prometheus/releases/download/$version" \
        "$archive.tar.gz" sha256sums.txt "$tool" "$archive/promtool"
      ;;
    regctl)
      # renovate: datasource=github-releases depName=regclient/regclient
      version=v0.12.1
      install_release "https://github.com/regclient/regclient/releases/download/$version" \
        regctl-linux-amd64 "https://api.github.com/repos/regclient/regclient/releases/tags/$version" "$tool"
      ;;
    shellcheck)
      # renovate: datasource=github-releases depName=koalaman/shellcheck
      version=v0.12.0
      install_release "https://github.com/koalaman/shellcheck/releases/download/$version" \
        "shellcheck-$version.linux.x86_64.tar.gz" "https://api.github.com/repos/koalaman/shellcheck/releases/tags/$version" \
        "$tool" "shellcheck-$version/shellcheck"
      ;;
    syft)
      # renovate: datasource=github-releases depName=anchore/syft
      version=v1.58.0
      install_release "https://github.com/anchore/syft/releases/download/$version" \
        "syft_${version#v}_linux_amd64.tar.gz" "syft_${version#v}_checksums.txt" "$tool" syft
      ;;
    trivy)
      # renovate: datasource=github-releases depName=aquasecurity/trivy
      version=v0.77.0
      install_release "https://github.com/aquasecurity/trivy/releases/download/$version" \
        "trivy_${version#v}_Linux-64bit.tar.gz" "trivy_${version#v}_checksums.txt" "$tool" trivy
      ;;
    *)
      printf 'Unknown CI tool: %s\n' "$tool" >&2
      exit 1
      ;;
  esac
done
