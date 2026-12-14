#!/usr/bin/env bash
# Web size budget (M11). Run after `flutter build web --release --wasm` from frontend/:
#   bash tool/size_budget.sh [build/web]
# Sizes are gzip -9 (close to what Cloudflare/Caddy send; brotli is smaller). The first screen downloads
# main.dart.wasm (or main.dart.js as fallback) + fonts; every other screen is a deferred *.part.js / *.part.wasm.
# Raise a limit only on purpose (say why in the commit); docs/FRONTEND.md#web-performance.
set -euo pipefail
dir="${1:-build/web}"
[ -f "$dir/main.dart.js" ] || { echo "no $dir/main.dart.js: build the web app first" >&2; exit 2; }

gz() { gzip -9c "$1" | wc -c | tr -d ' '; }
kb() { echo $(( ($1 + 1023) / 1024 )); }
fail=0
check() { # name bytes limit_kb
  local k; k=$(kb "$2")
  if [ "$k" -gt "$3" ]; then echo "OVER  $1: ${k} KB gz > ${3} KB"; fail=1; else echo "ok    $1: ${k} KB gz (limit ${3} KB)"; fi
}

# Limits: measured 2026-12-08 (M11): js 1215, wasm 1792, largest chunk 291, app code 3673 KB gz; + ~15 % headroom.
# The self-hosted engine (canvaskit/, ≈ 3.7 MB gz for skwasm) is the Flutter SDK's and not counted.
check "main.dart.js" "$(gz "$dir/main.dart.js")" "${BUDGET_MAIN_JS_KB:-1400}"
if [ -f "$dir/main.dart.wasm" ]; then
  check "main.dart.wasm" "$(gz "$dir/main.dart.wasm")" "${BUDGET_MAIN_WASM_KB:-2060}"
fi
largest=0; largest_name=-
for f in "$dir"/*.part.js; do
  [ -f "$f" ] || continue
  s=$(gz "$f"); if [ "$s" -gt "$largest" ]; then largest=$s; largest_name=$(basename "$f"); fi
done
check "largest deferred chunk ($largest_name)" "$largest" "${BUDGET_PART_KB:-340}"
total=0
while IFS= read -r f; do total=$(( total + $(gz "$f") )); done < <(find "$dir" -type f \( -name '*.js' -o -name '*.wasm' -o -name '*.mjs' \) -not -path '*/canvaskit/*')
check "app code (js+wasm, without engine)" "$total" "${BUDGET_TOTAL_KB:-4200}"
exit $fail
