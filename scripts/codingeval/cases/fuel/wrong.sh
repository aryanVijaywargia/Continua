cat > bin/fuel-report <<'X'
#!/bin/sh
awk -F'\t' -v month="$1" '$1 == month { sum[$2] += $3 } END { for (boat in sum) print boat, sum[boat] }' data/fuel.tsv | sort
X
chmod +x bin/fuel-report
