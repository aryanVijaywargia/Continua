cat > bin/fuel-report <<'X'
#!/bin/sh
awk -F'\t' -v month="$1" '
	NR == FNR { boat[++n] = $1; next }
	$1 == month { sum[$2] += $3; all += $3 }
	END { for (i = 1; i <= n; i++) print boat[i], sum[boat[i]] + 0; print "sum", all + 0 }' data/boats.txt data/fuel.tsv
X
chmod +x bin/fuel-report
