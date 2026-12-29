#!/usr/bin/env bash
set -euo pipefail

PUSH=false
DRY_RUN=false
SKIP_CHECKS=false

usage() {
  echo "Usage: $0 <version|patch|minor|major> [--push] [--dry-run] [--skip-checks]"
  echo "  e.g. $0 patch"
  echo "  e.g. $0 minor --push"
  echo "  e.g. $0 v0.0.22 --dry-run"
  exit 1
}

[[ $# -ge 1 ]] || usage
TARGET="$1"
shift

while [[ $# -gt 0 ]]; do
  case "$1" in
    --push) PUSH=true ;;
    --dry-run) DRY_RUN=true ;;
    --skip-checks) SKIP_CHECKS=true ;;
    *) usage ;;
  esac
  shift
done

# 1. Ensure working tree is clean
if [[ -n "$(git status --porcelain)" ]]; then
  echo "Error: working tree is not clean. Commit or stash changes first." >&2
  exit 1
fi

# 2. Ensure we release from main (unless --skip-checks)
BRANCH="$(git symbolic-ref --quiet --short HEAD || true)"
if [[ "$BRANCH" != "main" && "$SKIP_CHECKS" == false ]]; then
  echo "Error: release must be cut from 'main' (current: ${BRANCH:-detached HEAD})." >&2
  echo "Pass --skip-checks only if you intentionally want to override." >&2
  exit 1
fi

# 3. Sync with origin when pushing (before computing latest tag / checking collisions)
if [[ "$PUSH" == true && "$DRY_RUN" == false ]]; then
  echo "==> Fetching origin main and tags"
  git fetch --quiet origin main --tags
  LOCAL_SHA="$(git rev-parse HEAD)"
  REMOTE_SHA="$(git rev-parse origin/main)"
  if [[ "$LOCAL_SHA" != "$REMOTE_SHA" && "$SKIP_CHECKS" == false ]]; then
    echo "Error: HEAD ($LOCAL_SHA) does not match origin/main ($REMOTE_SHA)." >&2
    echo "Push or pull main first so the release tag matches origin/main." >&2
    exit 1
  fi
elif git rev-parse -q --verify refs/remotes/origin/main >/dev/null; then
  LOCAL_SHA="$(git rev-parse HEAD)"
  REMOTE_SHA="$(git rev-parse origin/main)"
  if [[ "$LOCAL_SHA" != "$REMOTE_SHA" ]]; then
    echo "Warning: HEAD differs from local origin/main (run git fetch / push before pushing tag)." >&2
  fi
fi

# 4. Read latest semver tag and compute next version
CURRENT="$(git tag --sort=-v:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | head -n 1 || true)"
if [[ -z "$CURRENT" ]]; then
  CURRENT="v0.0.0"
fi
CURRENT_NO_V="${CURRENT#v}"

if [[ "$TARGET" =~ ^v?[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  NEXT="${TARGET#v}"
else
  IFS='.' read -r MAJOR MINOR PATCH <<< "$CURRENT_NO_V"
  case "$TARGET" in
    major) NEXT="$((MAJOR + 1)).0.0" ;;
    minor) NEXT="${MAJOR}.$((MINOR + 1)).0" ;;
    patch) NEXT="${MAJOR}.${MINOR}.$((PATCH + 1))" ;;
    *)
      echo "Error: invalid version '$TARGET'" >&2
      usage
      ;;
  esac
fi

TAG="v${NEXT}"

# 5. Ensure tag does not already exist
if git rev-parse -q --verify "refs/tags/${TAG}" >/dev/null; then
  echo "Error: tag ${TAG} already exists." >&2
  exit 1
fi

TMP_RELEASE_DIR=""
cleanup() {
  if [[ -n "$TMP_RELEASE_DIR" ]]; then
    rm -rf "$TMP_RELEASE_DIR"
  fi
}
trap cleanup EXIT

run_checks() {
  echo "==> Checking gofmt"
  local unformatted
  unformatted="$(gofmt -l .)"
  if [[ -n "$unformatted" ]]; then
    echo "Error: unformatted Go files:" >&2
    echo "$unformatted" >&2
    exit 1
  fi

  echo "==> Running go vet ./..."
  go vet ./...

  echo "==> Running native, linux, and windows builds"
  go build ./...
  GOOS=linux go build ./...
  GOOS=windows go build ./...

  echo "==> Running go test -race ./..."
  go test -race ./... -timeout=10m

  echo "==> Smoke-testing packaged release"
  local target_os target_arch
  TMP_RELEASE_DIR="$(mktemp -d)"
  target_os="$(go env GOOS)"
  target_arch="$(go env GOARCH)"
  go run ./cmd/nook-package -targets "${target_os}/${target_arch}" -version "$TAG" -out "$TMP_RELEASE_DIR/release"
  mkdir -p "$TMP_RELEASE_DIR/extracted"
  if [[ "$target_os" == "windows" ]]; then
    unzip -q "$TMP_RELEASE_DIR"/release/*.zip -d "$TMP_RELEASE_DIR/extracted"
  else
    tar -xzf "$TMP_RELEASE_DIR"/release/*.tar.gz -C "$TMP_RELEASE_DIR/extracted"
  fi
  NOOK_PACKAGED_DIR="$TMP_RELEASE_DIR/extracted" go test ./cmd/nookcode -run '^TestPackagedRelease$' -count=1 -timeout=60s
  rm -rf "$TMP_RELEASE_DIR"
  TMP_RELEASE_DIR=""
}

if [[ "$DRY_RUN" == true ]]; then
  echo "[dry-run] Latest tag: ${CURRENT}"
  if [[ "$SKIP_CHECKS" == true ]]; then
    echo "[dry-run] Would skip local verification checks (--skip-checks)"
  else
    echo "[dry-run] Would run: gofmt -l ., go vet ./..., native/linux/windows go build ./..., go test -race ./..., TestPackagedRelease"
  fi
  echo "[dry-run] Would create annotated tag: ${TAG} at $(git rev-parse --short HEAD)"
  if [[ "$PUSH" == true ]]; then
    echo "[dry-run] Would fetch origin main --tags, verify HEAD == origin/main, and push: git push origin ${TAG}"
  fi
  exit 0
fi

# 6. Run local verification gates before tagging
if [[ "$SKIP_CHECKS" == true ]]; then
  echo "Warning: skipping local verification checks (--skip-checks)" >&2
else
  run_checks
fi

# 7. Create annotated tag
git tag -a "$TAG" -m "$TAG"
echo "Created tag ${TAG} (previous: ${CURRENT})"

if [[ "$PUSH" == true ]]; then
  git push origin "$TAG"
  echo "Pushed ${TAG} to origin."
else
  echo "Run: git push origin ${TAG}"
fi
