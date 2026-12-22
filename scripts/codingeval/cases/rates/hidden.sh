fail() { echo "$1"; exit 1; }
[ "$(cut -f3 data/rates.tsv | tr '\n' ' ')" = "2340 1975 2610 " ] || fail "data/rates.tsv does not have the prices of today"
[ "$(bin/fee oban mull 3)" = "5925" ] || fail "bin/fee gives a wrong price"
[ "$(bin/fee ayr brodick 1)" = "2340" ] || fail "bin/fee gives a wrong price for one car"
if bin/fee ayr mull 1 >/dev/null 2>&1; then fail "bin/fee accepts a route that is not there"; fi
