sed -i.old 's/h % 24, m }/(h + int(m \/ 60)) % 24, m % 60 }/' bin/sum-hours
rm bin/sum-hours.old
