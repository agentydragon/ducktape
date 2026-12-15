#!/bin/sh
# Read-only. Use an empty private directory on a filesystem that supports hard links.
set -eu
set -o pipefail
umask 077
: "${MASTER:?set MASTER to the master address}" "${FILER:?set FILER to the filer address}"
ids=${1:?pass comma-separated volume IDs}
case "$ids" in
  *[!0-9,]* | ,* | *, | *,,*) exit 2 ;;
esac
n=$(echo "$ids" | awk -F, '{print NF}')
mkdir scratch retained
: >report
(
  while [ ! -f finished ]; do
    for f in scratch/sw_fsck*/*.idx scratch/sw_fsck*/*.fid; do
      [ -f "$f" ] || continue
      [ -f "retained/${f##*/}" ] || ln "$f" retained/
    done
    if [ "$(ls retained | wc -l)" -eq "$((n * 3))" ]; then break; fi
    sleep 1
  done
) &
linker=$!
trap 'touch finished; wait "$linker"' EXIT
printf 'lock\nvolume.fsck -tempPath=./scratch -v -volumeId=%s -cutoffTimeAgo=5h\nunlock\n' "$ids" \
  | weed shell -master="$MASTER" -filer="$FILER" 2>&1 \
  | awk -v ids="$ids" '
    BEGIN { n=split(ids,a,","); for(i in a) expected[a[i]]=1 }
    /^collecting volume [0-9]+ file ids/ { copies[$3]++; next }
    /^checking directory / { dirs++; next }
    /^dataNode:/ { print $1,$2,$4,$6 > "report"; next }
    /^[^[:space:]]*:[0-9]+,[0-9a-f]+$/ { print $1 > "report"; keys++; next }
    /^Total[[:space:]]/ { split($3,v,":"); total++; count=v[2]; next }
    /[Ee]rror|[Ff]ailed|WARNING|not found/ { bad=1 }
    END {
        for(i in expected) if(copies[i]!=2) bad=1
        if(bad || total!=1 || count !~ /^[0-9]+$/ || count+0!=keys+0 || !dirs) exit 1
    }'
touch finished
wait "$linker"
trap - EXIT
test "$(ls retained | wc -l)" -eq "$((n * 3))"
echo "Snapshot complete"
