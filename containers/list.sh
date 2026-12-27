# Prints one JSON object per container. Asking for "{{json .}}" would make
# Docker measure every container's size on disk, which is slow.
label() { printf '{{json (.Label "com.docker.compose.%s")}}' "$1"; }
try ps -a --no-trunc --format '{"id":{{json .ID}},"name":{{json .Names}},"image":{{json .Image}},"state":{{json .State}},"status":{{json .Status}},"ports":{{json .Ports}},"project":'"$(label project)"',"folder":'"$(label project.working_dir)"'}' || fail
echo "@@$as"; printf '%s\n' "$out"
