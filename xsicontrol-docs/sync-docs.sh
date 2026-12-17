#!/bin/sh
# Mirror the XSI documentation (../xsi-docs) into the XSI Control site.
#
# Keep the Control-specific landing, setup and deployment pages intact.
# Rewrite shared docs in a temporary copy so local pages are never edited.
set -eu
cd "$(dirname "$0")"

shared=$(mktemp -d)
trap 'rm -rf "$shared"' EXIT
cp -R ../xsi-docs/content/docs/. "$shared/"

# /models/ lists Router API prices. Control's /pricing/ lists hosting plans.
# BSD sed takes an explicit empty backup suffix. GNU sed omits it.
set -- -i
if [ "$(uname -s)" = Darwin ]; then set -- -i ''; fi
find "$shared" -name '*.md' -exec sed "$@" \
    -e 's#https://api\.xsirouter\.com#https://api.xsicontrol.com#g' \
    -e 's#官方服务；自行部署时替换为你的 API 域名#XSI Control；自行部署时替换为你的 API 域名#' \
    -e 's#Hosted service; replace with your own API domain when self-hosting#XSI Control; replace with your own API domain when self-hosting#' \
    -e 's#(/models/)#(https://xsirouter.com/models/)#g' \
    -e 's#(/en/models/)#(https://xsirouter.com/en/models/)#g' \
    {} +

rsync -a --delete \
    --exclude '/_index*.md' \
    --exclude 'getting-started/_index*.md' \
    --exclude 'getting-started/quick-start*.md' \
    --exclude 'getting-started/introduction*.md' \
    --exclude 'concepts/byok*.md' \
    --exclude 'deployment/_index*.md' \
    --exclude 'deployment/docker-compose*.md' \
    "$shared/" content/docs/

cp ../xsi-docs/content/about/_index.md ../xsi-docs/content/about/_index.en.md content/about/
# Control links to the certificate center because the local directory belongs to Router.
for page in _index.md _index.en.md; do
    sed -e 's#(/supporters/)#(https://v.xabclabs.com/supporters/)#g' \
        -e 's#(/en/supporters/)#(https://v.xabclabs.com/supporters/)#g' \
        "../xsi-docs/content/license/$page" > "content/license/$page"
done
cp ../xsi-docs/content/services/_index.md ../xsi-docs/content/services/_index.en.md content/services/
cp ../xsi-docs/templates/about.html templates/about.html
