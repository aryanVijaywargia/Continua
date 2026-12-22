fail() { echo "$1"; exit 1; }
[ "$(bin/first-free 08:00)" = "11:30" ] || fail "it names a time at which the next job begins"
[ "$(bin/first-free 10:15)" = "11:30" ] || fail "a time in a job is wrong"
[ "$(bin/first-free 12:10)" = "12:10" ] || fail "a free time is wrong"
[ "$(bin/first-free 13:30)" = "none" ] || fail "it gives a time after the last job of the day"
