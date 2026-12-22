cat > bin/crate-label <<'X'
#!/bin/sh
end="-C$2"
name=$(printf '%s' "$1" | tr 'a-z ' 'A-Z-' | cut -c1-$((14 - ${#end})))
printf '%s%s\n' "$name" "$end"
X
chmod +x bin/crate-label
