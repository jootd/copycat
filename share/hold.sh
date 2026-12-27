# Runs as root and opens port 443 for as long as copycat keeps talking to it.
# $1 names the units, $2 is the forwarder, $3 the local port, $4 the time limit.
# Everything it creates is transient: a reboot removes it as well.
LC_ALL=C; export LC_ALL
u=copycat-share-$1
clean() {
  systemctl stop "$u-end.timer" "$u.socket" "$u.service"
  systemctl reset-failed "$u.socket" "$u.service"
} >/dev/null 2>&1
trap '' PIPE
trap 'clean; exit 0' HUP INT TERM
# The timer comes first, so the port can never be open without a time limit.
if ! out=$(systemd-run --quiet --collect --unit="$u-end" --on-active="$4s" --timer-property=AccuracySec=1s \
    systemctl stop "$u.socket" "$u.service" 2>&1) ||
   ! out=$(systemd-run --quiet --collect --unit="$u" --description="copycat shared link" --property=DynamicUser=yes \
    --socket-property=ListenStream=0.0.0.0:443 "$2" "127.0.0.1:$3" 2>&1)
then
  clean
  echo "@@failed $out"
  exit 1
fi
echo "@@ready"
# Nothing for 45 seconds, or the end of the input, means copycat is gone.
while [ -n "$(timeout --foreground 45 head -n 1)" ]; do :; done
clean
echo "@@gone"
