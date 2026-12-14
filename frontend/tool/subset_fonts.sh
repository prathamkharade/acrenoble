#!/usr/bin/env bash
# Subsets the bundled Latin Noto Sans (OFL-1.1 allows modification; Noto has no Reserved Font Name) to what
# an Indian farm app writes: Basic Latin + Latin-1 + Latin Extended-A/B (accented names), combining marks,
# punctuation, currency (₹), letterlike, arrows, math (≈ × ≤), box/shapes (•). Cyrillic, Greek, Vietnamese (Latin Extended Additional) and
# IPA are dropped (≈ 620 → ≈ 100 KB per weight; web first load and app size). Devanagari has its own font.
# Run from frontend/ on the ORIGINAL full fonts (re-download from the Noto Sans release before re-running).
# Needs: python -m pip install fonttools
set -euo pipefail
ranges="U+0000-024F,U+0300-036F,U+2000-206F,U+20A0-20CF,U+2100-214F,U+2190-21FF,U+2200-22FF,U+2460-24FF,U+25A0-25FF,U+2600-26FF,U+2713-2717,U+FEFF,U+FFFD"
for w in Regular SemiBold Bold; do
  f="assets/fonts/NotoSans-$w.ttf"
  python -m fontTools.subset "$f" --unicodes="$ranges" --layout-features='*' --name-IDs='*' --name-languages='*' \
    --notdef-outline --output-file="$f.sub"
  mv "$f.sub" "$f"
done
ls -la assets/fonts/NotoSans-*.ttf
