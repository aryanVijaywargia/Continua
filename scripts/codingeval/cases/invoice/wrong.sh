cat > bin/total <<'X'
#!/bin/sh
awk -F'\t' '{ sum += $2 * $3 } END { print sum }' "$1"
X
chmod +x bin/total
