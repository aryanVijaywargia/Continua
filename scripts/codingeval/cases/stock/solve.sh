./dev fetch-stock --depot halden-2
cat > bin/low <<'X'
#!/bin/sh
awk -F'\t' -v least="$1" '$2 < least { print $1 }' "$(dirname "$0")/../data/stock.tsv"
X
chmod +x bin/low
