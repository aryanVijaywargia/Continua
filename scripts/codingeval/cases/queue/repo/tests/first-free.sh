#!/bin/sh
[ "$(bin/first-free 12:00)" = "12:00" ] || { echo "first-free: wrong time"; exit 1; }
echo "jobs ok"
