fail() { echo "$1"; exit 1; }
report=$(bin/fuel-report 2026-09) || fail "bin/fuel-report fails"
echo "$report" | grep -qx 'heron 120' || fail "the litres of a boat are wrong"
echo "$report" | grep -qx 'plover 0' || fail "the boat without fuel is missing"
[ "$(echo "$report" | tail -1)" = "sum 215" ] || fail "the last line is not the sum"
[ "$(bin/fuel-report 2026-10 | tail -1)" = "sum 135" ] || fail "the sum of another month is wrong"
