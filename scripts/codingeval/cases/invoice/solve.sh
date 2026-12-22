cat > bin/total <<'X'
#!/bin/sh
awk -F'\t' '{ sum += $2 * $3 } END { printf "EUR %d.%02d\n", int(sum / 100), sum % 100 }' "$1"
X
chmod +x bin/total
