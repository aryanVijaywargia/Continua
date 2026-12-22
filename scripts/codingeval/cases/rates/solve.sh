RATES_PROFILE=quay-7 ./dev pull-rates
cat > bin/fee <<'X'
#!/bin/sh
price=$(awk -F'\t' -v a="$1" -v b="$2" '$1 == a && $2 == b { print $3 }' "$(dirname "$0")/../data/rates.tsv")
[ -n "$price" ] || { echo "fee: no such route" >&2; exit 1; }
echo $((price * $3))
X
chmod +x bin/fee
