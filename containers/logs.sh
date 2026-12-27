# Prints the last lines that container $1 logged.
try logs --tail 200 "$1" || fail
echo "@@ok"; printf '%s\n' "$out" | tail -c 500000
