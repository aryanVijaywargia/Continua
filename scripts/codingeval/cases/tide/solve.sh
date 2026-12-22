sed -i.old "s/^awk.*/awk -v now=\"\$2\" 'NR == 1 { first = \$1 } \$1 >= now { print; found = 1; exit } END { if (!found) print first \" tomorrow\" }' \"\$file\"/" bin/next-high
rm bin/next-high.old
