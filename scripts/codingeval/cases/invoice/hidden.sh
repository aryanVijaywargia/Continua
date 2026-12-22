fail() { echo "$1"; exit 1; }
case "$(bin/total data/17.tsv)" in
*123.45*) ;;
*12345*) fail "the total is in cents, as the bookkeeping wanted it before" ;;
*) fail "the total is wrong" ;;
esac
case "$(bin/total data/18.tsv)" in *48.00*) ;; *) fail "a round total is wrong" ;; esac
