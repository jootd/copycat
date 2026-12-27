# Prints every systemd service as Key=Value blocks, then the installed ones
# that systemd has not loaded because they are neither running nor enabled.
LC_ALL=C; export LC_ALL
if ! [ -d /run/systemd/system ]; then echo "@@none"; exit 0; fi
echo "@@units"
systemctl show '*.service' --no-pager -p Id,Description,LoadState,ActiveState,SubState,UnitFileState
echo "@@files"
systemctl list-unit-files --type=service --no-legend --no-pager
