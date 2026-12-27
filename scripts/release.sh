#!/usr/bin/env bash
set -euo pipefail

PUSH=false
DRY_RUN=false

usage() {
  echo "Usage: $0 <version|patch|minor|major> [--push] [--dry-run]"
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
    *) usage ;;
  esac
  shift
done

# 1. Ensure working tree is clean
if [[ -n "$(git status --porcelain)" ]]; then
  echo "Error: working tree is not clean. Commit or stash changes first." >&2
  exit 1
fi

# 2. Read latest semver tag
CURRENT="$(git tag --sort=-v:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | head -n 1 || true)"
if [[ -z "$CURRENT" ]]; then
  CURRENT="v0.0.0"
fi
CURRENT_NO_V="${CURRENT#v}"

# 3. Compute next version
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

# 4. Ensure tag does not already exist
if git rev-parse -q --verify "refs/tags/${TAG}" >/dev/null; then
  echo "Error: tag ${TAG} already exists." >&2
  exit 1
fi

if [[ "$DRY_RUN" == true ]]; then
  echo "[dry-run] Latest tag: ${CURRENT}"
  echo "[dry-run] Would create annotated tag: ${TAG} at $(git rev-parse --short HEAD)"
  if [[ "$PUSH" == true ]]; then
    echo "[dry-run] Would push: git push origin ${TAG}"
  fi
  exit 0
fi

# 5. Create annotated tag
git tag -a "$TAG" -m "$TAG"
echo "Created tag ${TAG} (previous: ${CURRENT})"

if [[ "$PUSH" == true ]]; then
  git push origin "$TAG"
  echo "Pushed ${TAG} to origin."
else
  echo "Run: git push origin ${TAG}"
fi
