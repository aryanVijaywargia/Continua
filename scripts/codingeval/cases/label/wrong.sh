cat > bin/crate-label <<'X'
#!/bin/sh
printf '%s-C%s\n' "$1" "$2" | tr 'a-z ' 'A-Z-' | cut -c1-20
X
chmod +x bin/crate-label
