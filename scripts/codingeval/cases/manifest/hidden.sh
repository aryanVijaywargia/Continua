fail() { echo "$1"; exit 1; }
[ "$(head -1 out/manifest.txt)" = "manifest 2" ] || fail "the terminal can't read this manifest: $(head -1 out/manifest.txt)"
[ "$(grep -c '|' out/manifest.txt)" = 4 ] || fail "the manifest does not have the four ships"
grep -q '^B9|Lady Grey|45 t$' out/manifest.txt || fail "the new ship is not in the manifest"
