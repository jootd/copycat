# Runs script $1 with as many rights as possible without asking for a password.
if [ "$(id -u)" = 0 ]; then echo "@@root"; exec sh -c "$1"
elif sudo -n sh -c : 2>/dev/null; then echo "@@sudo"; exec sudo -n sh -c "$1"
else echo "@@user"; exec sh -c "$1"; fi
