# Prints the last lines service $1 logged, without sudo if $2 is "nosudo". Many servers show these only to root
# or to members of a group. journalctl may say so, or just find no entries.
LC_ALL=C; export LC_ALL
read_logs() { "$@" journalctl -u "$unit" -n 200 --no-pager -o short-iso 2>/dev/null; }
unit=$1
out=$(read_logs env)
if [ "$(id -u)" != 0 ]; then
  readable=
  for f in /var/log/journal/*/system.journal /run/log/journal/*/system.journal; do
    [ -r "$f" ] && readable=1
  done
  if [ -z "$readable" ]; then
    if [ "$2" != nosudo ] && sudo -n true 2>/dev/null; then out=$(read_logs sudo -n)
    else
      # A user can always read what their own services logged.
      case $out in ''|*'-- No entries --'*) echo "@@denied"; exit 0 ;; esac
    fi
  fi
fi
case $out in '-- No entries --') out= ;; esac
echo "@@ok"; printf '%s\n' "$out"
