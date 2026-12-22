fail() { echo "$1"; exit 1; }
[ "$(bin/sum-hours data/tue.txt)" = "28:15" ] || fail "more than a day is wrong"
printf '00:50\n00:50\n00:50\n' > hidden.txt
[ "$(bin/sum-hours hidden.txt)" = "02:30" ] || fail "the minutes do not carry over"
: > hidden.txt
[ "$(bin/sum-hours hidden.txt)" = "00:00" ] || fail "an empty file is wrong"
[ "$(bin/sum-hours data/mon.txt)" = "15:45" ] || fail "a normal day is wrong"
