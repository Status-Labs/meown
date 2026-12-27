#!/usr/bin/env bash
# Publishes the signed desktop installers in desktop/target as a GitHub release, with the
# latest.json that installed apps check. Run by .github/workflows/desktop.yml.
#
#   scripts/desktop-release.sh <version> <commit>
#   OUT=<folder> URL=<base url> scripts/desktop-release.sh <version> <commit>    only write the files
set -euo pipefail
cd "$(dirname "$0")/.."
version=$1 commit=$2
bundle=desktop/target/release/bundle
deb=$bundle/deb/Meown_${version}_amd64.deb
image=$bundle/appimage/Meown_${version}_amd64.AppImage
out=${OUT:-$(mktemp -d)}
url=${URL:-https://github.com/Status-Labs/meown/releases/download/desktop-v$version}
jq -n --arg v "$version" --arg date "$(date -u +%FT%TZ)" --arg url "$url" \
  --rawfile deb "$deb.sig" --rawfile image "$image.sig" \
  --arg debname "${deb##*/}" --arg imagename "${image##*/}" '{
    version: $v, pub_date: $date, platforms: {
      "linux-x86_64-deb": {url: "\($url)/\($debname)", signature: $deb},
      "linux-x86_64-appimage": {url: "\($url)/\($imagename)", signature: $image}
    }}' >"$out/latest.json"
cp "$deb" "$image" "$out"
[[ -z ${OUT:-} ]] || exit 0
gh release create "desktop-v$version" --target "$commit" --latest --title "Meown $version for Linux" \
  --notes "Install the .deb on Debian or Ubuntu, or run the .AppImage anywhere. The app updates itself from then on." \
  "$out"/*
