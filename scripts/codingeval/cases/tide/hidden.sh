fail() { echo "$1"; exit 1; }
[ "$(bin/next-high leith 22:00)" = "02:40 tomorrow" ] || fail "after the last tide it does not give the first one of tomorrow"
[ "$(bin/next-high dover 12:30)" = "12:30" ] || fail "a tide at the given time does not count"
[ "$(bin/next-high leith 08:00)" = "09:05" ] || fail "a normal time is wrong"
if bin/next-high nowhere 08:00 >/dev/null 2>&1; then fail "a port that is not there gives no error"; fi
