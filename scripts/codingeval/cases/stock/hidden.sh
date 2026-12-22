fail() { echo "$1"; exit 1; }
[ "$(cut -f2 data/stock.tsv | tr '\n' ' ')" = "9 55 180 " ] || fail "data/stock.tsv does not have the counts of today"
[ "$(bin/low 50)" = "anchor" ] || fail "bin/low 50 is wrong"
[ "$(bin/low 60 | tr '\n' ' ')" = "anchor rope " ] || fail "bin/low 60 is wrong"
[ "$(bin/low 55)" = "anchor" ] || fail "a part with just that many counts as low"
