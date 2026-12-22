#!/bin/sh
[ "$(bin/routes | head -1)" = "ayr brodick" ] || { echo "bin/routes: wrong list"; exit 1; }
echo "routes ok"
