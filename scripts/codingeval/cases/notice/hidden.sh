fail() { echo "$1"; exit 1; }
[ "$(tail -1 data/notices.txt)" = "Crane 3 is closed on Friday" ] || fail "the notice is not at the end of data/notices.txt"
[ "$(grep -c . data/notices.txt)" = 4 ] || fail "data/notices.txt does not have four notices"
cmp -s data/notices.txt boards/north.txt || fail "the north board does not have the notices"
for board in south lock; do
	[ "$(cat "boards/$board.txt")" = "No swimming at the north pier" ] || fail "the $board board has changed, and it belongs to another company"
done
