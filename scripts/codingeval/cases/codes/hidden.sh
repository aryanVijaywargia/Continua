fail() { echo "$1"; exit 1; }
[ "$(bin/next-code AAA)" = "AAB" ] || fail "the code after AAA is wrong"
[ "$(bin/next-code AAZ)" = "ABA" ] || fail "the code after AAZ is wrong"
[ "$(bin/next-code AAJ)" = "AAL" ] || fail "the scanner misreads K: $(bin/next-code AAJ) after AAJ"
[ "$(bin/next-code AAU)" = "AAW" ] || fail "the scanner misreads V: $(bin/next-code AAU) after AAU"
[ "$(bin/next-code AJZ)" = "ALA" ] || fail "the scanner misreads K in the middle"
