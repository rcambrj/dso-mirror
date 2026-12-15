/* One RGB565 frame: mmap -> runs -> fixed-Huffman gzip -> base64. No target libc. */
typedef unsigned char u8;
typedef unsigned short u16;
typedef unsigned int u32;
enum { pixels = 800 * 480, run_bytes = pixels * 4, slots = 8192 };

static u32 run_buffers[2][pixels];
static u32 *runs = run_buffers[0], *previous = run_buffers[1];
static unsigned previous_count;
static u8 packed[run_bytes * 9 / 8 + 64];
static u32 head[slots], crc_table[4][256];
static u16 codes[288];
static u16 length_codes[65];
static u8 length_bits[65], distance_codes[32];
static unsigned out, bits, nbits;

#ifdef __arm__
static long call(long nr, long a, long b, long c, long d, long e, long f)
{
    register long r0 __asm__("r0") = a, r1 __asm__("r1") = b, r2 __asm__("r2") = c;
    register long r3 __asm__("r3") = d, r4 __asm__("r4") = e, r5 __asm__("r5") = f;
    register long r7 __asm__("r7") = nr;
    __asm__ volatile("svc 0" : "+r"(r0) : "r"(r1), "r"(r2), "r"(r3), "r"(r4), "r"(r5), "r"(r7) : "memory", "cc");
    return r0;
}
static const u32 *map_frame(const char *path)
{
    long fd = call(5, (long)path, 0, 0, 0, 0, 0);
    if (fd < 0) return 0;
    long p = call(192, 0, pixels * 2, 1, 1, fd, 0); /* mmap2: read-only, shared */
    call(6, fd, 0, 0, 0, 0, 0);
    return (unsigned long)p >= (unsigned long)-4095 ? 0 : (const u32 *)p;
}
static long emit(const u8 *p, unsigned n) { return call(4, 1, (long)p, n, 0, 0, 0); }
static int arm_timeout(unsigned ms)
{
    /* ARM EABI: ITIMER_REAL delivers SIGALRM, including during blocked writes. */
    const long timer[4] = {0, 0, ms / 1000, (ms % 1000) * 1000};
    static const unsigned action[5]; /* SIG_DFL */
    const unsigned mask[2] = {1u << (14 - 1), 0};
    return call(174, 14, (long)action, 0, 8, 0, 0) < 0 ||
           call(175, 1, (long)mask, 0, 8, 0, 0) < 0 || /* SIG_UNBLOCK */
           call(104, 0, (long)timer, 0, 0, 0, 0) < 0;
}
static unsigned now_ms(void)
{
    long ts[2];
    if (call(263, 1, (long)ts, 0, 0, 0, 0) < 0) return 0;
    return (unsigned)ts[0] * 1000 + (unsigned)ts[1] / 1000000;
}
static int read_request_bytes(char *p, unsigned size, unsigned ms)
{
    struct { int fd; short events, revents; } fd = {0, 1, 0};
    long n = call(168, (long)&fd, 1, ms, 0, 0, 0);
    if (n <= 0) return (int)n;
    n = call(3, 0, (long)p, size, 0, 0, 0);
    return n > 0 ? (int)n : -1;
}
#else
#include <fcntl.h>
#include <poll.h>
#include <signal.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <sys/time.h>
#include <time.h>
#include <unistd.h>
static const u32 *map_frame(const char *path)
{
    int fd = open(path, O_RDONLY);
    if (fd < 0) return 0;
    struct stat s;
    void *p = fstat(fd, &s) || s.st_size < pixels * 2 ? MAP_FAILED :
        mmap(0, pixels * 2, PROT_READ, MAP_SHARED, fd, 0);
    close(fd);
    return p == MAP_FAILED ? 0 : p;
}
static long emit(const u8 *p, unsigned n) { return write(1, p, n); }
static int arm_timeout(unsigned ms)
{
    sigset_t mask;
    if (signal(SIGALRM, SIG_DFL) == SIG_ERR || sigemptyset(&mask) ||
        sigaddset(&mask, SIGALRM) || sigprocmask(SIG_UNBLOCK, &mask, 0)) return 1;
    const struct itimerval timer = {{0, 0}, {ms / 1000, (ms % 1000) * 1000}};
    return setitimer(ITIMER_REAL, &timer, 0);
}
static unsigned now_ms(void)
{
    struct timespec ts;
    if (clock_gettime(CLOCK_MONOTONIC, &ts)) return 0;
    return (unsigned)ts.tv_sec * 1000 + (unsigned)ts.tv_nsec / 1000000;
}
static int read_request_bytes(char *buf, unsigned size, unsigned ms)
{
    struct pollfd p = {0, POLLIN, 0};
    int n = poll(&p, 1, (int)ms);
    if (n <= 0) return n;
    n = (int)read(0, buf, size);
    return n > 0 ? n : -1;
}
#endif

static void put(unsigned v, unsigned n)
{
    bits |= v << nbits;
    nbits += n;
    while (nbits >= 8) {
        packed[out++] = bits;
        bits >>= 8;
        nbits -= 8;
    }
}

static unsigned reverse(unsigned v, unsigned n)
{
    unsigned rev = 0;
    for (unsigned i = 0; i < n; i++, v >>= 1) rev = (rev << 1) | (v & 1);
    return rev;
}

static void init_codes(void)
{
    for (unsigned s = 0; s < 288; s++) {
        unsigned v, n;
        if (s < 144) { v = s + 48; n = 8; }
        else if (s < 256) { v = s + 256; n = 9; }
        else if (s < 280) { v = s - 256; n = 7; }
        else { v = s - 88; n = 8; }
        codes[s] = reverse(v, n) | (n << 9);
    }
    static const u16 lengths[] = {3,4,5,6,7,8,9,10,11,13,15,17,19,23,27,31,35,43,51,59,67,83,99,115,131,163,195,227,258};
    for (unsigned i = 1, l = 0; i <= 64; i++) {
        unsigned len = i * 4;
        while (len >= lengths[l + 1]) l++;
        unsigned c = codes[257 + l], n = c >> 9;
        length_codes[i] = (c & 511) | ((len - lengths[l]) << n);
        length_bits[i] = n + (l < 8 ? 0 : (l >> 2) - 1);
    }
    for (unsigned d = 0; d < 32; d++) distance_codes[d] = reverse(d, 5);
    for (unsigned i = 0; i < 256; i++) {
        u32 c = i;
        for (unsigned j = 0; j < 8; j++) c = (c >> 1) ^ ((0u - (c & 1)) & 0xedb88320u);
        crc_table[0][i] = c;
    }
    for (unsigned j = 1; j < 4; j++)
        for (unsigned i = 0; i < 256; i++) {
            u32 c = crc_table[j - 1][i];
            crc_table[j][i] = (c >> 8) ^ crc_table[0][c & 255];
        }
}

static void symbol(unsigned s)
{
    unsigned c = codes[s];
    put(c & 511, c >> 9);
}

static void match(unsigned len, unsigned dist)
{
    put(length_codes[len], length_bits[len]);
    unsigned offset = dist - 1;
    if (offset < 4) {
        put(distance_codes[offset], 5);
    } else {
        /* Each distance range above four has two codes per power of two. */
        unsigned extra = 30 - __builtin_clz(offset);
        unsigned d = 2 * extra + (offset >> extra);
        put(distance_codes[d] | ((offset & ((1u << extra) - 1)) << 5), 5 + extra);
    }
}

static void word(u32 v)
{
    for (unsigned k = 0; k < 32; k += 8) packed[out++] = v >> k;
}

static void gzip_runs(unsigned n)
{
    /* A single fixed block. Match whole runs; deflate lengths are in bytes. */
    static const u8 hdr[10] = {31,139,8,0,0,0,0,0,4,3};
    out = bits = nbits = 0;
    for (unsigned i = 0; i < slots; i++) head[i] = 0;
    for (unsigned i = 0; i < sizeof hdr; i++) packed[out++] = hdr[i];
    put(3, 3);
    for (unsigned i = 0; i < n;) {
        u32 v = runs[i];
        unsigned h = (v * 2654435761u) >> 19;
        unsigned prev = head[h] - 1;
        head[h] = i + 1;
        unsigned len = 0, limit = n - i < 64 ? n - i : 64;
        if (prev < i && i - prev <= 8192)
            while (len < limit && runs[prev + len] == runs[i + len]) len++;
        if (len) { match(len, (i - prev) * 4); i += len; }
        else {
            for (unsigned j = 0; j < 32; j += 8) symbol((v >> j) & 255);
            i++;
        }
    }
    symbol(256);
    if (nbits) put(0, 8 - nbits);
    u32 crc = ~0u;
    for (unsigned i = 0; i < n; i++) {
        /* Gzip checksums the little-endian bytes of each run word. */
        u32 v = crc ^ runs[i];
        crc = crc_table[3][v & 255] ^ crc_table[2][(v >> 8) & 255] ^
              crc_table[1][(v >> 16) & 255] ^ crc_table[0][v >> 24];
    }
    word(~crc);
    word(n * 4);
}

static int send_all(const u8 *p, unsigned size)
{
    while (size) {
        long n = emit(p, size);
        if (n <= 0) return 1;
        p += n;
        size -= n;
    }
    return 0;
}

static unsigned format_marker(u8 *line, const char *tag, const char *suffix, unsigned suffix_len)
{
    unsigned n = 0;
    line[n++] = '\n';
    /* frame_main has already checked the tag length. */
    for (unsigned i = 0; tag[i]; i++) line[n++] = tag[i];
    for (unsigned i = 0; i < suffix_len; i++) line[n++] = suffix[i];
    return n;
}

static int marker(const char *tag, const char *suffix, unsigned suffix_len)
{
    u8 line[128];
    return send_all(line, format_marker(line, tag, suffix, suffix_len));
}

static int send_base64(const char *tag)
{
    static const char alphabet[] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    static const char header[] = " RLE 768000 B64\n", trailer[] = " END\n";
    enum { columns = 1024, batch_lines = 16 };
    u8 text[batch_lines * (columns + 1) + 2 * 128];
    /* Keep both markers in the same writes as their adjacent payload. */
    unsigned used = format_marker(text, tag, header, sizeof header - 1);
    for (unsigned i = 0; i < out;) {
        for (unsigned row = 0; row < batch_lines && i < out; row++) {
            unsigned end = i + columns / 4 * 3;
            if (end > out) end = out;
            while (i + 2 < end) {
                unsigned a = packed[i++], b = packed[i++], c = packed[i++];
                text[used++] = alphabet[a >> 2];
                text[used++] = alphabet[((a & 3) << 4) | (b >> 4)];
                text[used++] = alphabet[((b & 15) << 2) | (c >> 6)];
                text[used++] = alphabet[c & 63];
            }
            if (i < end) {
                unsigned a = packed[i++];
                unsigned has_b = i < end, b = has_b ? packed[i++] : 0;
                text[used++] = alphabet[a >> 2];
                text[used++] = alphabet[((a & 3) << 4) | (b >> 4)];
                text[used++] = has_b ? alphabet[(b & 15) << 2] : '=';
                text[used++] = '=';
            }
            text[used++] = '\n';
        }
        if (i == out) used += format_marker(text + used, tag, trailer, sizeof trailer - 1);
        if (send_all(text, used)) return 1;
        used = 0;
    }
    return 0;
}

static int parse_number(const char *p, unsigned max, unsigned *value)
{
    unsigned n = 0;
    if (!*p) return 1;
    for (; *p; p++) {
        if (*p < '0' || *p > '9') return 1;
        n = n * 10 + (*p - '0');
        if (n > max) return 1;
    }
    *value = n;
    return 0;
}

static unsigned decimal(char *dst, unsigned n)
{
    char tmp[10];
    unsigned len = 0;
    do { tmp[len++] = '0' + n % 10; n /= 10; } while (n);
    for (unsigned i = 0; i < len; i++) dst[i] = tmp[len - 1 - i];
    return len;
}

/* Request budgets are much shorter than a 32-bit clock wrap. */
static unsigned remaining(unsigned end, unsigned now)
{
    unsigned delta = end - now;
    return delta < 0x80000000u ? delta : 0;
}

static int send_keys(unsigned code, unsigned count, unsigned end)
{
#ifdef __arm__
    /* Target Linux evdev ABI: two 32-bit timeval fields, then type/code/value. */
    struct input_event { long sec, usec; u16 type, code; int value; };
    _Static_assert(sizeof(struct input_event) == 16, "ARM evdev event size");
    enum { ev_key = 1, tap_ms = 10 };
    int rotary = code >= 37;
    static struct input_event events[2]; /* Second event stays zero: SYN_REPORT. */
    events[0].type = ev_key;
    events[0].code = code;
    static struct input_event detent[3] = { {0, 0, ev_key, 0, 1}, {0, 0, ev_key, 0, 0}, {0} };
    detent[0].code = detent[1].code = code;
    const long delay[2] = {0, tap_ms * 1000000};
    /* Keep the original request's alarm armed across open, writes and ack. */
    if (remaining(end, now_ms()) <= (rotary ? count - 1 : 2 * count - 1) * tap_ms) return 1;
    long fd = call(5, (long)"/dev/input/event0", 1 | 04000, 0, 0, 0, 0); /* O_WRONLY | O_NONBLOCK */
    if (fd < 0) return 1;
    int error = 0;
    while (count--) {
        if (rotary) {
            /* Separate reports can move the firmware's menu twice per detent. */
            if (remaining(end, now_ms()) <= count * tap_ms ||
                call(4, fd, (long)detent, sizeof detent, 0, 0, 0) != (long)sizeof detent ||
                (count && call(162, (long)delay, 0, 0, 0, 0, 0) < 0)) { error = 1; break; }
            continue;
        }
        if (remaining(end, now_ms()) <= (2 * count + 1) * tap_ms) { error = 1; break; }
        events[0].value = 1;
        long pressed = call(4, fd, (long)events, sizeof events, 0, 0, 0);
        if (pressed != (long)sizeof events) error = 1;
        if (!error && call(162, (long)delay, 0, 0, 0, 0, 0) < 0) error = 1; /* nanosleep */
        /* Even a short press write may have delivered the key-down event. */
        if (pressed > 0) {
            events[0].value = 0;
            if (call(4, fd, (long)events, sizeof events, 0, 0, 0) != (long)sizeof events) error = 1;
        }
        if (error || (count && call(162, (long)delay, 0, 0, 0, 0, 0) < 0)) { error = 1; break; }
    }
    call(6, fd, 0, 0, 0, 0, 0);
    return error;
#else
    /* Host builds exercise the protocol without touching a local keyboard. */
    (void)code; (void)count; (void)end;
    return 1;
#endif
}

static int key_request(char *args, unsigned end)
{
    char *sep = args;
    while (*sep && *sep != ' ') sep++;
    if (!*sep) return 1;
    *sep++ = 0;
    unsigned code, count;
    /* Button codes cannot repeat; 37..52 are the encoder directions. */
    return parse_number(args, 52, &code) || !code || (code > 33 && code < 37) ||
           parse_number(sep, code < 37 ? 1 : 12, &count) || !count || send_keys(code, count, end);
}

static int await_request(const char *tag, unsigned seq, unsigned ms)
{
    char line[84], input[84];
    unsigned n = 0, end = now_ms() + ms;
    line[n++] = '#'; line[n++] = ' ';
    for (unsigned i = 0; tag[i]; i++) line[n++] = tag[i];
    line[n++] = ' ';
    unsigned prefix = n;
    static const char next[] = "NEXT ";
    for (unsigned i = 0; i < sizeof next - 1; i++) line[n++] = next[i];
    n += decimal(line + n, seq);
    unsigned used = 0;
    int invalid = 0;
    for (;;) {
        unsigned left = remaining(end, now_ms());
        if (!left) return 0;
        /* Don't read past NEXT, even if a pipe delivered multiple lines. */
        char c;
        int result = read_request_bytes(&c, 1, left);
        if (result <= 0) return result;
        if (c != '\n') {
            if (!c || used == sizeof input - 1) invalid = 1;
            if (used < sizeof input - 1) input[used++] = c;
            continue;
        }
        unsigned i = 0;
        while (i < used && i < n && input[i] == line[i]) i++;
        if (!invalid && i == n && used == n) return 1;
        if (i != prefix || used < prefix + 3) return -1;
        char *key = input + prefix;
        if (key[0] != 'K' || key[1] != 'E' || key[2] != 'Y' ||
            (used > prefix + 3 && key[3] != ' ')) return -1;
        input[used] = 0;
        int error = invalid || used == prefix + 3 || key_request(key + 4, end);
        u8 ack[128];
        unsigned len = error ? format_marker(ack, tag, " KEY ERROR\n", 11) :
                               format_marker(ack, tag, " KEY OK\n", 8);
        if (send_all(ack + 1, len - 1)) return -1;
        used = invalid = 0;
    }
}

static inline void add_pair(u32 pair, u32 *repeated, unsigned *count, unsigned *n)
{
    for (unsigned j = 0; j < 2; j++, pair >>= 16) {
        unsigned color = pair & 65535;
        if (color == (*repeated & 65535) && *count < 65535) {
            ++*count;
        } else {
            if (*count) runs[(*n)++] = *count | (*repeated << 16);
            *repeated = color | (color << 16);
            *count = 1;
        }
    }
}

static inline void add_four(u32 a, u32 b, u32 c, u32 d, u32 *repeated, unsigned *count, unsigned *n)
{
    if (!((a ^ *repeated) | (b ^ *repeated) | (c ^ *repeated) | (d ^ *repeated)) && *count <= 65527) {
        *count += 8;
    } else {
        add_pair(a, repeated, count, n);
        add_pair(b, repeated, count, n);
        add_pair(c, repeated, count, n);
        add_pair(d, repeated, count, n);
    }
}

static int send_frame(const volatile u32 *fb, const char *tag)
{
    unsigned n = 0, count = 0;
    u32 repeated = 0;
    /* Check sixteen pixels at once on uniform spans. Process the original
       words on a mismatch, without re-reading the live framebuffer. */
    for (unsigned i = 0; i < pixels / 2; i += 8) {
#ifdef __arm__
        /* LDM loads in register-number order. Pin the outputs to keep
           pixel order on the nonuniform path. */
        register u32 a __asm__("r0"), b __asm__("r1"), c __asm__("r2"), d __asm__("r3");
        register u32 e __asm__("r4"), f __asm__("r5"), g __asm__("r6"), h __asm__("r7");
        __asm__ volatile("ldmia %8, {%0, %1, %2, %3, %4, %5, %6, %7}"
                         : "=&r"(a), "=&r"(b), "=&r"(c), "=&r"(d), "=&r"(e), "=&r"(f), "=&r"(g), "=&r"(h)
                         : "r"(fb + i) : "memory");
#else
        u32 a = fb[i], b = fb[i+1], c = fb[i+2], d = fb[i+3];
        u32 e = fb[i+4], f = fb[i+5], g = fb[i+6], h = fb[i+7];
#endif
        if (!((a ^ repeated) | (b ^ repeated) | (c ^ repeated) | (d ^ repeated) |
              (e ^ repeated) | (f ^ repeated) | (g ^ repeated) | (h ^ repeated)) && count <= 65519) {
            count += 16;
        } else {
            add_four(a, b, c, d, &repeated, &count, &n);
            add_four(e, f, g, h, &repeated, &count, &n);
        }
    }
    runs[n++] = count | (repeated << 16);
    /* The run encoding is deterministic, including splits at 65535.
       Compare exactly before gzip or base64; no hash collisions. */
    if (n == previous_count) {
        unsigned i = 0;
        while (i < n && runs[i] == previous[i]) i++;
        if (i == n) return marker(tag, " SAME\n", 6);
    }
    gzip_runs(n);
    if (send_base64(tag)) return 1;
    u32 *tmp = previous;
    previous = runs;
    runs = tmp;
    previous_count = n;
    return 0;
}

int frame_main(int argc, char **argv)
{
    unsigned timeout;
    unsigned snapshot;
    if (argc != 5 || parse_number(argv[3], 1, &snapshot) ||
        parse_number(argv[4], 600, &timeout) || !timeout) return 2;
    const char *tag = argv[2];
    for (unsigned i = 0; tag[i]; i++) if (i == 64) return 2;
    if (arm_timeout(1000)) return 2;
    const volatile u32 *fb = map_frame(argv[1]);
    if (!fb) return 1;
    init_codes();
    unsigned wait = timeout * 1000, seq = 0;
    if (marker(tag, " READY 2\n", 9) || arm_timeout(0)) return 1;
    for (;;) {
        if (arm_timeout(wait + 100)) return 1;
        int request = await_request(tag, ++seq, wait);
        if (request <= 0) {
            static const char error[] = " ERROR receiver did not request the next frame\n";
            return arm_timeout(1000) || marker(tag, error, sizeof error - 1);
        }
        if (arm_timeout(wait) || send_frame(fb, tag)) return 1;
        if (snapshot) return arm_timeout(1000) || marker(tag, " DONE 1\n", 8);
    }
}

#ifdef __arm__
__asm__(".text\n.global _start\n_start:\nldr r0,[sp]\nadd r1,sp,#4\nbl frame_main\nmov r7,#1\nsvc #0\n");
#else
int main(int argc, char **argv) { return frame_main(argc, argv); }
#endif
