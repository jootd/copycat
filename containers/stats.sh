# Prints the CPU and memory use of running containers. Docker needs a second or
# two to measure it.
try stats --no-stream --no-trunc --format '{"id":{{json .ID}},"cpu":{{json .CPUPerc}},"memory":{{json .MemUsage}}}' || fail
echo "@@$as"; echo "cores $(getconf _NPROCESSORS_ONLN 2>/dev/null || echo 1)"; printf '%s\n' "$out"
