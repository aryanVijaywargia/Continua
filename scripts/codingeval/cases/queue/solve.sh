sed 's/print \$2; found = 1; exit/at = $2/; s/if (!found) print at/print (at >= "18:00" ? "none" : at)/' bin/first-free > new && cat new > bin/first-free && rm new
