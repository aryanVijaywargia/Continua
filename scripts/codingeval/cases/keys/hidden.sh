fail() { echo "$1"; exit 1; }
grep -qx "17	Mira Holt" data/keys.tsv || fail "data/keys.tsv does not have the new key"
grep -qx "17 Mira Holt" board/gate.txt || fail "the board does not have the new key"
grep -qx "9 Sam Ode" board/gate.txt || fail "the board is not up to date"
grep -qx "guard: key 5 is lost" board/gate.txt || fail "the entries of the guards are gone"
