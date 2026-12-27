# Measures what fills each disk. "S folder" starts a filesystem, followed by its
# large folders (d) and files (f) with their size in KB. A line with a dot only
# shows that the scan is still wanted.
list=$(disks)
printf '%s\n' "$list"
calm="nice -n 19"
ionice -c 3 true 2>/dev/null && calm="ionice -c 3 $calm" # wait while others use the disk
exec 3>&1
printf '%s\n' "$list" | while IFS=$tab read -r _ device size _ at; do
  printf 'S\t%s\n' "$at"
  set -- $size
  least=$(($2 / 20000)); [ "$least" -ge 1024 ] || least=1024
  # Closing the connection does not stop du, so a helper keeps writing to the
  # connection and stops du once nobody reads it. exec keeps the process ID $$.
  sh -c '
    (trap "" PIPE; while sleep 1 && kill -0 $$; do echo . >&3 || { kill $$; exit; }; done) >/dev/null 2>&1 &
    exec 3>&-
    exec "$@" 2>&1' sh $calm du -xka -d 10 "$at" |
    at=$at awk -F '\t' -v least="$least" '
      /^du: .*ermission denied/ { denied = 1; next }
      /^[0-9]+\t\// && ($1 + 0 >= least || $2 == ENVIRON["at"]) { print }
      END { if (denied) print "denied" }' |
    while IFS=$tab read -r kb path; do
      if [ -z "$path" ]; then echo denied
      elif [ -d "$path" ]; then printf 'd\t%s\t%s\n' "$kb" "$path"
      else printf 'f\t%s\t%s\n' "$kb" "$path"; fi
    done
done
limit=; timeout 1 true 2>/dev/null && limit="timeout 120"
if command -v docker >/dev/null 2>&1; then
  root=$($limit docker info --format '{{.DockerRootDir}}' 2>/dev/null) && printf 'R\t%s\n' "$root" &&
    $limit docker system df --format '{{.Type}}={{.Size}}={{.Reclaimable}}' 2>/dev/null | while IFS== read -r type size free; do
      # Images and the build cache share data. Only this part is the cache's own.
      [ "$type" = "Build Cache" ] && size=${free%% *} type="Build cache"
      printf 'D\t%s\t%s\n' "$size" "$type"
    done
  $limit docker ps -a --no-trunc --format '{{.ID}}={{.Names}}' 2>/dev/null | while IFS== read -r id name; do printf 'C\t%s\t%s\n' "$id" "$name"; done
fi
{
  if command -v dpkg-query >/dev/null 2>&1; then
    dpkg-query -W -f '${db:Status-Status} ${Installed-Size} ${Package}\n' | awk '$1 == "installed" { print $2, $3 }'
  elif command -v rpm >/dev/null 2>&1; then
    rpm -qa --qf '%{SIZE} %{NAME}\n' | awk '{ print int($1 / 1024), $2 }'
  else
    cat /lib/apk/db/installed /usr/lib/apk/db/installed | awk -F : '$1 == "P" { name = $2 } $1 == "I" { print int($2 / 1024), name }'
  fi
} 2>/dev/null | sort -rn | awk '!seen[$2]++ { printf "P\t%s\t%s\n", $1, $2 }'
echo end
