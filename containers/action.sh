# $1 is start, stop or restart. The rest are container IDs.
try "$@" || fail
echo "@@ok"
