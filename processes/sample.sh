# Prints a snapshot of the server in sections that start with "@@name".
# $1 is 1 when listening ports are wanted.
LC_ALL=C; export LC_ALL
if [ -r /proc/self/stat ] && [ -r /proc/meminfo ]; then
  echo "@@linux $$ $PPID $(getconf PAGESIZE 2>/dev/null || echo 4096)"
  echo "@@cpu"; grep '^cpu' /proc/stat
  echo "@@mem"; grep -E '^(MemTotal|MemFree|MemAvailable|Buffers|Cached):' /proc/meminfo
  echo "@@load"; cat /proc/loadavg
  echo "@@uptime"; cat /proc/uptime
  echo "@@stat"; cat /proc/[0-9]*/stat 2>/dev/null
  echo "@@ps"
  ps -ww -eo pid=,user:32=,args= 2>/dev/null || ps -o pid,user,args 2>/dev/null
  if [ "$1" = 1 ]; then
    echo "@@ports"
    ss -ltnup 2>/dev/null || netstat -ltnup 2>/dev/null
  fi
else
  echo "@@ps-only $$ $PPID"
  echo "@@sysctl"; sysctl hw.ncpu hw.memsize hw.physmem kern.boottime vm.loadavg 2>/dev/null
  echo "@@now"; date +%s
  echo "@@full"; ps -axww -o pid=,ppid=,rss=,pcpu=,stat=,user=,lstart=,command=
  echo "@@comm"; ps -ax -o pid=,comm=
fi
echo "@@end"
