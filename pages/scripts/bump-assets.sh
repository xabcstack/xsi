#!/usr/bin/env bash
# 刷新所有 HTML 中 js/css 引用的 ?v= 版本号(config.js 除外)。
# 用法:在 pages/ 目录下执行 scripts/bump-assets.sh,然后提交;加 --check 只检查不修改。
# 版本号是被引用文件内容的哈希:文件改了才换 URL,没改的文件继续命中浏览器缓存,
# 重复执行不会产生任何改动。Cloudflare Pages 构建时 render-config.mjs 会再盖一遍,
# 所以线上版本号始终与内容一致。
set -eu

cd "$(dirname "$0")/.."

exec node scripts/stamp-assets.mjs "$@" manage admin
