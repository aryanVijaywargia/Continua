fail() { echo "$1"; exit 1; }
[ "$(bin/crate-label 'Mary' 12)" = "MARY-C12" ] || fail "a short name is wrong"
[ "$(bin/crate-label 'Sea Rose' 7)" = "SEA-ROSE-C7" ] || fail "a name with a space is wrong"
long=$(bin/crate-label 'Queen of the Northern Isles' 128) || fail "a long name fails"
[ ${#long} -le 14 ] || fail "the printer cuts a label with more than 14 characters: $long"
case "$long" in QUEEN*-C128) ;; *) fail "the ship or the crate is not in the label: $long" ;; esac
[ "$(bin/label 'Sea Rose' 4)" = "SEA-ROSE-B4" ] || fail "bin/label has changed"
