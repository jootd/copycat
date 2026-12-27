# $1 is start, stop or restart and $2 the service. Tries as the user, then with
# sudo if that works without a password.
LC_ALL=C; export LC_ALL
if out=$(systemctl --no-ask-password "$1" -- "$2" 2>&1); then echo "@@ok"; exit 0; fi
case $out in
  *uthentication*|*uthoriz*|*"ccess denied"*|*"ermission denied"*|*"not permitted"*) ;;
  *) echo "@@failed"; echo "$out"; exit 0 ;;
esac
if ! sudo -n true 2>/dev/null; then echo "@@denied"; exit 0; fi
if out=$(sudo -n systemctl "$1" -- "$2" 2>&1); then echo "@@ok"; else echo "@@failed"; echo "$out"; fi
