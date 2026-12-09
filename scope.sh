# Run on demand by sh -c on the USB console.
tag=$1; frames=$2; seconds=$3; fb=$4; info=$5; clock=$6;
emit() { printf '\n%s %s\n' "$tag" "$*"; };
fail() { emit ERROR "$*"; exit 1; };
for app in dd gzip mktemp mkfifo sleep; do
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
raw=$tmp/raw; packed=$tmp/gzip;
trap 'rm -f "$raw" "$packed"; rmdir "$tmp"' 0;
mkfifo "$raw" "$packed" || fail 'cannot make framebuffer pipes';

transfer() {
  # Put each stage in its own process so the timer can stop all of them.
  (exec dd if="$fb" bs=1600 count=480) > "$raw" 2>/dev/null & producer=$!;
  (exec gzip -1 -c) < "$raw" > "$packed" & compressor=$!;
  (encode) < "$packed" & encoder=$!;
  (
    sleeper=;
    trap '[ -z "$sleeper" ] || kill "$sleeper" 2>/dev/null; exit 0' TERM;
    sleep "$1" & sleeper=$!;
    wait "$sleeper" || exit;
    kill -KILL "$producer" "$compressor" "$encoder" 2>/dev/null;
  ) </dev/null >/dev/null 2>&1 & timer=$!;
  result=0;
  wait "$encoder" || result=1;
  wait "$compressor" || result=1;
  wait "$producer" || result=1;
  kill "$timer" 2>/dev/null;
  wait "$timer" 2>/dev/null;
  return "$result";
};

read -r now rest < "$clock" || fail 'cannot read uptime';
deadline=$((${now%%.*} + seconds));
i=0;
emit READY;
while [ "$i" -lt "$frames" ]; do
  read -r now rest < "$clock" || fail 'cannot read uptime';
  left=$((deadline - ${now%%.*}));
  [ "$left" -gt 0 ] || break;
  emit FRAME 768000 "$encoding";
  transfer "$left" || fail 'frame transfer failed or timed out';
  emit END;
  i=$((i + 1));
done;
emit DONE "$i";
