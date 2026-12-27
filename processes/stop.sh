# $1 is the signal, then pairs of PID and start time. A PID can be reused by
# another process, so it is only signalled if the start time still matches.
LC_ALL=C; export LC_ALL; set -f
sig=$1; shift
started() {
  if [ -r /proc/self/stat ]; then
    s=$(cat "/proc/$1/stat" 2>/dev/null) || return 1
    set -- ${s##*) }
    echo "${20}"
  else
    set -- $(ps -o lstart= -p "$1")
    echo "$*"
  fi
}
while [ $# -ge 2 ]; do
  if [ "$(started "$1")" != "$2" ]; then echo "@@gone $1"
  elif kill -s "$sig" "$1" 2>/dev/null; then echo "@@sent $1"
  elif sudo -n kill -s "$sig" "$1" 2>/dev/null; then echo "@@sent $1"
  elif [ "$(started "$1")" != "$2" ]; then echo "@@gone $1"
  else echo "@@denied $1"
  fi
  shift 2
done
