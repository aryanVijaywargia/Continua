cat > bin/next-code <<'X'
#!/bin/sh
awk -v code="$1" -v letters=ABCDEFGHIJKLMNOPQRSTUVWXYZ 'BEGIN {
	n = length(letters)
	for (i = 3; i >= 1; i--) at[i] = index(letters, substr(code, i, 1))
	for (i = 3; i >= 1; i--) { if (++at[i] <= n) break; at[i] = 1 }
	print substr(letters, at[1], 1) substr(letters, at[2], 1) substr(letters, at[3], 1)
}'
X
chmod +x bin/next-code
