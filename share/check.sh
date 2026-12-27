# Reports whether this server can be a relay. Changes nothing.
LC_ALL=C; export LC_ALL
proxy=
for p in /usr/lib/systemd/systemd-socket-proxyd /lib/systemd/systemd-socket-proxyd; do
  if [ -x "$p" ]; then proxy=$p; break; fi
done
[ -d /run/systemd/system ] && command -v systemd-run >/dev/null || proxy=
echo "@@proxy=$proxy"
for c in base64 timeout head; do command -v $c >/dev/null || echo "@@missing=$c"; done
if [ "$(id -u)" = 0 ]; then echo "@@admin=root"
elif command -v sudo >/dev/null; then echo "@@admin=sudo"; fi
command -v ss >/dev/null && [ -n "$(ss -Hltn "sport = :443")" ] && echo "@@busy=1"
set -- $SSH_CONNECTION
echo "@@address=$3"
