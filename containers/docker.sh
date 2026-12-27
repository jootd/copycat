# Comes before each of the scripts here. try runs docker as the user, or with
# sudo if that is needed and works without a password. The output is in $out.
LC_ALL=C; export LC_ALL
command -v docker >/dev/null 2>&1 || { echo "@@none"; exit 0; }
as=ok
try() {
  out=$(docker "$@" 2>&1) && return 0
  case $out in *"ermission denied"*) ;; *) return 1 ;; esac
  sudo -n true 2>/dev/null || { echo "@@denied"; exit 0; }
  as=sudo
  out=$(sudo -n docker "$@" 2>&1)
}
fail() { echo "@@failed"; printf '%s\n' "$out"; exit 0; }
