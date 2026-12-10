/* One RGB565 frame: mmap -> runs -> fixed-Huffman gzip -> base64. No target libc. */
typedef unsigned char u8;
typedef unsigned short u16;
typedef unsigned int u32;
enum { pixels = 800 * 480, run_bytes = pixels * 4, slots = 8192 };

static u32 runs[pixels];
static u8 packed[run_bytes * 9 / 8 + 64];
static u32 head[slots], crc_table[256];
static u16 codes[288];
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
static const u16 *map_frame(const char *path)
{
    long fd = call(5, (long)path, 0, 0, 0, 0, 0);
    if (fd < 0) return 0;
    long p = call(192, 0, pixels * 2, 1, 1, fd, 0); /* mmap2: read-only, shared */
    call(6, fd, 0, 0, 0, 0, 0);
    return (unsigned long)p >= (unsigned long)-4095 ? 0 : (const u16 *)p;
}
static long emit(const u8 *p, unsigned n) { return call(4, 1, (long)p, n, 0, 0, 0); }
static int arm_timeout(unsigned seconds)
{
    /* ARM EABI: ITIMER_REAL delivers SIGALRM, including during blocked writes. */
    const long timer[4] = {0, 0, seconds, 0};
    static const unsigned action[5]; /* SIG_DFL */
    const unsigned mask[2] = {1u << (14 - 1), 0};
    return call(174, 14, (long)action, 0, 8, 0, 0) < 0 ||
           call(175, 1, (long)mask, 0, 8, 0, 0) < 0 || /* SIG_UNBLOCK */
           call(104, 0, (long)timer, 0, 0, 0, 0) < 0;
}
#else
#include <fcntl.h>
#include <signal.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>
static const u16 *map_frame(const char *path)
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
static int arm_timeout(unsigned seconds)
{
    sigset_t mask;
    if (signal(SIGALRM, SIG_DFL) == SIG_ERR || sigemptyset(&mask) ||
        sigaddset(&mask, SIGALRM) || sigprocmask(SIG_UNBLOCK, &mask, 0)) return 1;
    alarm(seconds);
    return 0;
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
}

static void symbol(unsigned s)
{
    unsigned c = codes[s];
    put(c & 511, c >> 9);
}

static void match(unsigned len, unsigned dist)
{
    static const u16 lengths[] = {3,4,5,6,7,8,9,10,11,13,15,17,19,23,27,31,35,43,51,59,67,83,99,115,131,163,195,227,258};
    unsigned l = 28;
    while (len < lengths[l]) l--;
    symbol(257 + l);
    if (l >= 8 && l < 28) put(len - lengths[l], (l >> 2) - 1);
    unsigned d = 0, base = 1, step = 1;
    while (dist >= base + step) {
        base += step;
        if ((++d & 1) == 0 && d >= 4) step <<= 1;
    }
    put(reverse(d, 5), 5);
    if (d >= 4) put(dist - base, (d >> 1) - 1);
}

static void word(u32 v)
{
    for (unsigned k = 0; k < 32; k += 8) packed[out++] = v >> k;
}

static void gzip_runs(unsigned n)
{
    /* A single fixed block. Match whole runs; deflate lengths are in bytes. */
    static const u8 hdr[10] = {31,139,8,0,0,0,0,0,4,3};
    init_codes();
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
        if (len) { match(len * 4, (i - prev) * 4); i += len; }
        else {
            for (unsigned j = 0; j < 32; j += 8) symbol((v >> j) & 255);
            i++;
        }
    }
    symbol(256);
    if (nbits) put(0, 8 - nbits);
    for (unsigned i = 0; i < 256; i++) {
        u32 c = i;
        for (unsigned j = 0; j < 8; j++) c = (c >> 1) ^ ((0u - (c & 1)) & 0xedb88320u);
        crc_table[i] = c;
    }
    u32 crc = ~0u;
    for (unsigned i = 0; i < n; i++) {
        u32 v = runs[i];
        for (unsigned j = 0; j < 4; j++, v >>= 8) crc = (crc >> 8) ^ crc_table[(crc ^ v) & 255];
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

static int marker(const char *tag, const char *suffix, unsigned suffix_len)
{
    u8 line[96];
    unsigned n = 0;
    line[n++] = '\n';
    for (unsigned i = 0; tag[i]; i++) {
        if (i == 64) return 1;
        line[n++] = tag[i];
    }
    for (unsigned i = 0; i < suffix_len; i++) line[n++] = suffix[i];
    return send_all(line, n);
}

static int send_base64(void)
{
    static const char alphabet[] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    /* Batch 48 lines per write, keeping each line short for the console. */
    u8 text[48 * 77];
    for (unsigned i = 0; i < out;) {
        unsigned used = 0;
        while (used < sizeof text && i < out) {
            for (unsigned col = 0; col < 76 && i < out; col += 4) {
                unsigned a = packed[i++];
                unsigned has_b = i < out, b = has_b ? packed[i++] : 0;
                unsigned has_c = i < out, c = has_c ? packed[i++] : 0;
                text[used++] = alphabet[a >> 2];
                text[used++] = alphabet[((a & 3) << 4) | (b >> 4)];
                text[used++] = has_b ? alphabet[((b & 15) << 2) | (c >> 6)] : '=';
                text[used++] = has_c ? alphabet[c & 63] : '=';
            }
            text[used++] = '\n';
        }
        if (send_all(text, used)) return 1;
    }
    return 0;
}

int frame_main(int argc, char **argv)
{
    if (argc != 4) return 2;
    unsigned seconds = 0;
    for (const char *p = argv[3]; *p; p++) {
        if (*p < '0' || *p > '9') return 2;
        seconds = seconds * 10 + (*p - '0');
        if (seconds > 600) return 2;
    }
    if (!seconds || arm_timeout(seconds)) return 2;
    const volatile u16 *fb = map_frame(argv[1]);
    if (!fb) return 1;
    unsigned n = 0;
    for (unsigned i = 0; i < pixels;) {
        unsigned color = fb[i++], count = 1;
        while (i < pixels && count < 65535 && fb[i] == color) { i++; count++; }
        runs[n++] = count | (color << 16);
    }
    gzip_runs(n);
    static const char header[] = " RLE 768000 B64\n", end[] = " END\n";
    return marker(argv[2], header, sizeof header - 1) || send_base64() || marker(argv[2], end, sizeof end - 1);
}

#ifdef __arm__
__asm__(".text\n.global _start\n_start:\nldr r0,[sp]\nadd r1,sp,#4\nbl frame_main\nmov r7,#1\nsvc #0\n");
#else
int main(int argc, char **argv) { return frame_main(argc, argv); }
#endif
