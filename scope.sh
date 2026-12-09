# Run on demand by sh -c on the USB console.
tag=$1; frames=$2; seconds=$3; receiver_timeout=$4; fb=$5; info=$6; clock=$7;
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
for app in mktemp mkfifo; do
  command -v "$app" >/dev/null 2>&1 || fail "missing $app";
done;
if command -v uuencode >/dev/null 2>&1; then
  encoding=UU; encode() { exec uuencode -m frame; };
elif command -v base64 >/dev/null 2>&1; then
  encoding=B64; encode() { exec base64; };
else fail 'missing uuencode and base64'; fi;
[ -r "$fb" ] || fail 'framebuffer is not readable';
read -r size < "$info/virtual_size" && read -r stride < "$info/stride" &&
  read -r bpp < "$info/bits_per_pixel" && read -r pan < "$info/pan" || fail 'cannot read framebuffer geometry';
case "$size" in 800,480|800,960) ;; *) fail "unsupported virtual size $size";; esac;
[ "$stride:$bpp:$pan" = '1600:16:0,0' ] || fail "unsupported stride:bpp:pan $stride:$bpp:$pan";
tmp=$(mktemp -d "${TMPDIR:-/tmp}/dso-mirror.XXXXXX") || fail 'cannot make temporary directory';
packed=$tmp/gzip;
trap 'rm -f "$packed" "$tmp/helper" "$tmp/helper.gz"; rmdir "$tmp"' 0;
mkfifo "$packed" || fail 'cannot make framebuffer pipe';
install_native || fail 'cannot unpack native helper';

await_receiver() {
  # Async commands normally lose stdin; give this one the original console.
  (
    IFS= read -r reply && [ "$reply" = "# $tag NEXT $2" ];
  ) <&3 & receiver=$!;
  start_timer "$1" "$receiver";
  result=0;
  wait "$receiver" 2>/dev/null || result=1;
  stop_timer;
  return "$result";
};

transfer() {
  (exec "$tmp/helper" "$fb") > "$packed" & compressor=$!;
  (emit RLE 768000 "$encoding" && encode) < "$packed" & encoder=$!;
  start_timer "$1" "$compressor" "$encoder";
  result=0;
  wait "$encoder" || result=1;
  wait "$compressor" || result=1;
  stop_timer;
  return "$result";
};

exec 3<&0;
time_left() {
  read -r now rest < "$clock" || fail 'cannot read uptime';
  if [ "$1" -eq 0 ]; then left=$receiver_timeout; return 0; fi;
  left=$(($1 - ${now%%.*}));
  [ "$left" -gt 0 ] || return 1;
  [ "$left" -le "$receiver_timeout" ] || left=$receiver_timeout;
};
read -r now rest < "$clock" || fail 'cannot read uptime';
deadline=0;
[ "$seconds" -eq 0 ] || deadline=$((${now%%.*} + seconds));
i=0;
bounded_emit 1 READY || exit 1;
while [ "$frames" -eq 0 ] || [ "$i" -lt "$frames" ]; do
  time_left "$deadline" || break;
  if ! await_receiver "$left" "$((i + 1))"; then
    time_left "$deadline" || break;
    fail 'receiver did not request the next frame';
  fi;
  time_left "$deadline" || break;
  transfer "$left" || fail 'frame transfer failed or timed out';
  bounded_emit 1 END || exit 1;
  i=$((i + 1));
done;
bounded_emit 1 DONE "$i";
