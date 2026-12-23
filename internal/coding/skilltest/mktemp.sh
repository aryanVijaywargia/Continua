#!/bin/sh
# mktemp of macOS makes its files in a folder of all programs of the user, also when TMPDIR names another one.
flags= name=tmp
while getopts :dqut: option; do
  case $option in
    t) name=$OPTARG ;;
    [dqu]) flags="$flags -$option" ;;
    *) exec /usr/bin/mktemp "$@" ;;
  esac
done
[ "$OPTIND" -gt "$#" ] || exec /usr/bin/mktemp "$@"
exec /usr/bin/mktemp $flags "${TMPDIR:-${0%/*}/..}/$name.XXXXXXXXXX"
