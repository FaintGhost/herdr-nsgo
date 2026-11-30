#!/usr/bin/env bash
# Build and publish the Android release from this machine, the same way
# .github/workflows/release.yml does, for when GitHub Actions can't run.
#
#   scripts/release-local.sh [--dry-run] [--skip-tests] [VERSION]
#
# VERSION defaults to the next 1.0.N above both the latest release and the
# latest workflow run number, so a later CI run never reuses its tag.
# Signing uses the same keys as CI, kept out of git under .nsgo/:
#   .nsgo/android/debug.pem  APK signing key (CI secret ANDROID_DEBUG_PEM_B64)
#   .nsgo/updates.key        update signing key (CI secret NSGO_UPDATES_KEY)
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

dry_run=false
skip_tests=false
version=""
for arg in "$@"; do
  case "$arg" in
    --dry-run) dry_run=true ;;
    --skip-tests) skip_tests=true ;;
    -h | --help) sed -n '2,12p' "$0"; exit 0 ;;
    -*) echo "unknown option: $arg" >&2; exit 2 ;;
    *) version="${arg#v}" ;;
  esac
done

fail() { echo "release-local: $*" >&2; exit 1; }

[[ -f .nsgo/android/debug.pem ]] || fail "missing .nsgo/android/debug.pem: the APK would not upgrade installed copies"
[[ -f .nsgo/updates.key ]] || fail "missing .nsgo/updates.key: the appcast would not be signed"
if [[ -n "$(git status --porcelain)" ]]; then
  $dry_run || fail "working tree has changes; commit or stash them first"
  echo "release-local: dry run over uncommitted changes" >&2
fi

head=$(git rev-parse HEAD)
git fetch --quiet --tags origin
if ! $dry_run && [[ "$(git ls-remote origin refs/heads/main | cut -f1)" != "$head" ]]; then
  fail "HEAD ($head) is not origin/main; push it first so the release tag points at a published commit"
fi

if [[ -z "$version" ]]; then
  last_release=$(gh release view --json tagName --jq .tagName 2>/dev/null || echo v1.0.0)
  last_patch=${last_release##*.}
  last_run=$(gh run list --workflow release.yml --limit 1 --json number --jq '.[0].number' 2>/dev/null || echo 0)
  version="1.0.$(( (last_patch > last_run ? last_patch : last_run) + 1 ))"
fi
tag="v${version}"
apk="herdr-nsgo-${version}-android-arm64.apk"
echo "==> Release ${tag} from ${head:0:7}"

if ! $skip_tests; then
  echo "==> go test -race ./..."
  go test -race ./...
fi

notes=$(mktemp)
trap 'rm -f "$notes"' EXIT
prev_tag=$(git describe --tags --abbrev=0 2>/dev/null || true)
{
  echo "## herdr-nsgo ${tag}"
  echo ""
  if [[ -n "$prev_tag" ]]; then
    git log "${prev_tag}..HEAD" --pretty=format:"- %s (%h)" --no-merges
  else
    git log -n 10 --pretty=format:"- %s (%h)" --no-merges
  fi
  echo ""
} > "$notes"
cat "$notes"

echo "==> Build ${apk}"
NSGO_UPDATES_KEY="${NSGO_UPDATES_KEY:-$(cat .nsgo/updates.key)}" \
  go tool nsgo build -target android_arm64 -version "$version" \
  -ldflags "-X main.appBuildVersion=${version}" \
  -release-notes "$notes" -output dist

cd dist/releases
[[ -f "$apk" ]] || fail "build produced no ${apk}"
[[ -f appcast-android_arm64.xml ]] || fail "build produced no signed appcast"
shasum -a 256 "$apk" > "${apk}.sha256"
ls -lh "$apk" "${apk}.sha256" appcast-android_arm64.xml

if $dry_run; then
  echo "==> Dry run: built ${tag}, nothing published"
  exit 0
fi

assets=("$apk" "${apk}.sha256" appcast-android_arm64.xml)
if gh release view "$tag" >/dev/null 2>&1; then
  gh release upload "$tag" "${assets[@]}" --clobber
else
  gh release create "$tag" "${assets[@]}" --target "$head" \
    --title "herdr-nsgo ${tag}" --notes-file "$notes" --latest
fi
echo "==> Published ${tag}: $(gh release view "$tag" --json url --jq .url)"
