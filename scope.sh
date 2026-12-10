# Run on demand by sh -c on the USB console.
tag=$1; frames=$2; seconds=$3; receiver_timeout=$4; fb=$5; info=$6;
emit() { printf '\n%s %s\n' "$tag" "$*"; };
fail() { bounded_emit 1 ERROR "$*"; exit 1; };

start_timer() {
  (
    sleeper=;
    trap '[ -z "$sleeper" ] || kill "$sleeper" 2>/dev/null; exit 0' TERM;
    sleep "$1" & sleeper=$!;
    wait "$sleeper" || exit;
    shift;
    kill -KILL "$@" 2>/dev/null;
  ) </dev/null >/dev/null 2>&1 & timer=$!;
};

stop_timer() {
  kill "$timer" 2>/dev/null;
  wait "$timer" 2>/dev/null;
};

bounded_emit() {
  budget=$1; shift;
  (emit "$@") & marker=$!;
  start_timer "$budget" "$marker";
  result=0;
  wait "$marker" 2>/dev/null || result=1;
  stop_timer;
  return "$result";
};

command -v sleep >/dev/null 2>&1 || { emit ERROR 'missing sleep'; exit 1; };
command -v mktemp >/dev/null 2>&1 || fail 'missing mktemp';
[ -r "$fb" ] || fail 'framebuffer is not readable';
read -r size < "$info/virtual_size" && read -r stride < "$info/stride" &&
  read -r bpp < "$info/bits_per_pixel" && read -r pan < "$info/pan" || fail 'cannot read framebuffer geometry';
case "$size" in 800,480|800,960) ;; *) fail "unsupported virtual size $size";; esac;
[ "$stride:$bpp:$pan" = '1600:16:0,0' ] || fail "unsupported stride:bpp:pan $stride:$bpp:$pan";
tmp=$(mktemp -d "${TMPDIR:-/tmp}/dso-mirror.XXXXXX") || fail 'cannot make temporary directory';
trap 'rm -f "$tmp/helper" "$tmp/helper.gz"; rmdir "$tmp"' 0;
install_native || fail 'cannot unpack native helper';

"$tmp/helper" "$fb" "$tag" "$frames" "$seconds" "$receiver_timeout" || fail 'native capture failed or timed out';
