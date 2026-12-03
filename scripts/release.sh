#!/usr/bin/env bash
set -euo pipefail

if [[ $# -lt 1 ]]; then
  echo "usage: $0 <vX.Y.Z> [--all] [--dry-run]" >&2
  exit 2
fi

VERSION="$1"
shift
ALL=false
DRY_RUN=false
for arg in "$@"; do
  case "$arg" in
    --all) ALL=true ;;
    --dry-run) DRY_RUN=true ;;
    *) echo "unknown flag: $arg" >&2; exit 2 ;;
  esac
done

if [[ ! "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "invalid SemVer tag: $VERSION" >&2
  exit 2
fi

export CGO_ENABLED=0
export GOPRIVATE="github.com/vraxter/*"
WORKSPACE_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"

declare -A RELEASED=()

has_unreleased() {
  local dir="$1"
  local last_tag
  last_tag="$(git -C "$dir" describe --tags --abbrev=0 --match "v*" 2>/dev/null || true)"
  if [[ -z "$last_tag" ]]; then
    [[ "$(git -C "$dir" rev-list --count HEAD)" -gt 0 ]]
    return
  fi
  [[ "$(git -C "$dir" rev-list --count "${last_tag}..HEAD")" -gt 0 ]]
}

release_one() {
  local key="$1" folder="$2" gh="$3" subtag="$4"
  local dir="${WORKSPACE_ROOT}/${folder}"
  [[ -d "${dir}/.git" ]] || { echo "[SKIP] ${key}: not found at ${dir}"; return 0; }

  local branch dirty
  branch="$(git -C "$dir" rev-parse --abbrev-ref HEAD)"
  dirty="$(git -C "$dir" status --short | wc -l | tr -d ' ')"
  [[ "$branch" == "main" ]] || { echo "ERROR: ${key} on '${branch}' (must be main)" >&2; exit 1; }
  [[ "$dirty" == "0" ]] || { echo "ERROR: ${key} has uncommitted changes" >&2; exit 1; }

  git -C "$dir" fetch --tags --quiet
  if [[ -n "$(git -C "$dir" tag -l "$VERSION")" ]]; then
    echo "[SKIP] ${key}: tag ${VERSION} already exists"
    return 0
  fi

  local dep_bump=false
  if [[ "$key" == "ui" && -n "${RELEASED[core]:-}" ]]; then dep_bump=true; fi
  if [[ "$key" == "vraxter" && -f "${dir}/go.mod" ]] && [[ -n "${RELEASED[core]:-}${RELEASED[ui]:-}${RELEASED[hub]:-}" ]]; then dep_bump=true; fi

  if [[ "$ALL" != true && "$dep_bump" != true ]] && ! has_unreleased "$dir"; then
    echo "[UNCHANGED] ${key} — skipping"
    return 0
  fi

  echo ">>> Releasing ${gh} @ ${VERSION} (dep_bump=${dep_bump})"
  if [[ "$DRY_RUN" == true ]]; then
    RELEASED["$key"]="$VERSION"
    return 0
  fi

  if [[ "$key" == "ui" && -n "${RELEASED[core]:-}" ]]; then
    (cd "$dir" && go get "github.com/vraxter/core@${VERSION}" && go mod tidy)
    if [[ -n "$(git -C "$dir" status --short go.mod go.sum)" ]]; then
      git -C "$dir" add go.mod go.sum
      git -C "$dir" commit -m "build(deps): bump github.com/vraxter/core to ${VERSION}"
      git -C "$dir" push origin main
    fi
  fi

  if [[ "$key" == "vraxter" && -f "${dir}/go.mod" && "$dep_bump" == true ]]; then
    (
      cd "$dir"
      [[ -n "${RELEASED[core]:-}" ]] && go get "github.com/vraxter/core@${VERSION}"
      [[ -n "${RELEASED[ui]:-}" ]] && go get "github.com/vraxter/ui@${VERSION}"
      [[ -n "${RELEASED[hub]:-}" ]] && go get "github.com/vraxter/hub/client@${VERSION}"
      go mod tidy
    )
    if [[ -n "$(git -C "$dir" status --short go.mod go.sum)" ]]; then
      git -C "$dir" add go.mod go.sum
      git -C "$dir" commit -m "build(deps): align ecosystem modules to ${VERSION}"
      git -C "$dir" push origin main
    fi
  fi

  case "$key" in
    core)    (cd "$dir" && buf lint && go vet ./... && go test -count=1 ./pkg/... ./cmd/... ./internal/transport ./internal/llm) ;;
    sdks)    (cd "${dir}/go" && go test -count=1 ./...) && (cd "${dir}/cmd/vxpkg" && go test -count=1 ./...) ;;
    hub)     (cd "${dir}/client" && go test -count=1 ./...) && (cd "${dir}/cmd/vxhub" && go test -count=1 ./...) ;;
    ui)      (cd "$dir" && go vet ./... && go test -count=1 ./...) ;;
    vraxter) [[ -f "${dir}/go.mod" ]] && (cd "$dir" && go vet ./... && go test -count=1 ./...) ;;
  esac

  git -C "$dir" tag -a "$VERSION" -m "Release ${VERSION} (${gh})"
  local push_tags=("$VERSION")
  if [[ -n "$subtag" ]]; then
    git -C "$dir" tag -a "${subtag}/${VERSION}" -m "Go module ${subtag} ${VERSION}"
    push_tags+=("${subtag}/${VERSION}")
  fi
  git -C "$dir" push origin main
  git -C "$dir" push origin "${push_tags[@]}"
  RELEASED["$key"]="$VERSION"
  echo "    Published https://github.com/${gh}/releases/tag/${VERSION}"
}

release_one core vraxter-core vraxter/core ""
release_one sdks sdks vraxter/sdks "go"
release_one hub hub vraxter/hub "client"
release_one ui ui vraxter/ui ""
release_one vraxter vraxter vraxter/vraxter ""
