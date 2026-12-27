# Comes before scan.sh. disks prints a line for each filesystem kept on this
# computer: device, "size used free" in KB, the same for the number of files, and
# folder. Asking df about everything could hang on a dead network drive.
LC_ALL=C; export LC_ALL
tab=$(printf '\t')
numbers() {
  n=$(df "$1" "$2" 2>/dev/null | sed -n 's/^.* \([0-9][0-9]*\)  *\([0-9][0-9]*\)  *\([0-9][0-9]*\)  *[0-9-]*%\{0,1\} .*$/\1 \2 \3/p' | tail -n 1)
  echo "${n:-0 0 0}"
}
disks() {
  seen=" "
  while read -r device at type _; do
    case $type in
      ext[234] | xfs | btrfs | zfs | bcachefs | f2fs | jfs | reiserfs | nilfs2 | vfat | exfat | ntfs | ntfs3 | fuseblk) ;;
      overlay) [ "$at" = / ] || continue ;; # in containers
      *) continue ;;
    esac
    case $at in # spaces are written as \040
      *\\*) at=$(printf '%b' "$(printf '%s' "$at" | sed 's/\\\([0-7][0-7][0-7]\)/\\0\1/g')") ;;
    esac
    [ -d "$at" ] && id=$(stat -c %d "$at" 2>/dev/null) || continue
    case $seen in *" $id "*) continue ;; esac # the same files, mounted twice
    seen="$seen$id "
    printf 'M\t%s\t%s\t%s\t%s\n' "$device" "$(numbers -Pk "$at")" "$(numbers -Pi "$at")" "$at"
  done </proc/mounts
}
