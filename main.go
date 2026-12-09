package main

import (
	"bufio"
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"go.bug.st/serial"
)

//go:embed scope.sh
var scopeScript string

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func scopeCommand(tag string, frames, seconds, receiverTimeout, gzipLevel int, fullFrames bool, fb, info, clock string) string {
	return fmt.Sprintf(`sh -c "$(printf '%%b' "$dso_script")" dso-mirror %s %d %d %d %d %t %s %s %s; unset dso_script`,
		shellQuote(tag), frames, seconds, receiverTimeout, gzipLevel, fullFrames, shellQuote(fb), shellQuote(info), shellQuote(clock))
}

// A go-serial read timeout returns (0, nil), which is not an end of stream.
type serialReader struct {
	port  io.Reader
	ctx   context.Context
	bytes int64
}

func (r *serialReader) Read(p []byte) (int, error) {
	for {
		if err := r.ctx.Err(); err != nil {
			return 0, err
		}
		n, err := r.port.Read(p)
		r.bytes += int64(n)
		if n != 0 || err != nil {
			return n, err
		}
	}
}

func run(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("dso-mirror", flag.ContinueOnError)
	portName := fs.String("port", "", "CDC-ACM port (e.g. /dev/cu.usbmodem21201 or COM4)")
	list := fs.Bool("list", false, "list serial ports without opening them")
	frames := fs.Int("frames", 0, "maximum number of frames (0 for unlimited, up to 10000)")
	seconds := fs.Int("seconds", 0, "scope capture time limit in seconds (0 for unlimited, up to 600)")
	receiverTimeout := fs.Int("receiver-timeout", 5, "seconds to wait for a frame request or transfer (1–600)")
	gzipLevel := fs.Int("gzip-level", 1, "scope gzip compression level (1–9)")
	fullFrames := fs.Bool("full-frames", false, "send full framebuffer data even when the display has not changed")
	stats := fs.Bool("stats", false, "report script upload time, stream time, and serial bytes")
	out := fs.String("out", "captures", "parent directory for a new capture run")
	web := fs.Bool("web", false, "show the latest frame in a browser instead of saving PNGs")
	listen := fs.String("listen", "127.0.0.1:37620", "HTTP listen address for -web")
	swap := fs.Bool("swap-rb", true, "swap framebuffer red and blue to match the panel")
	login := fs.Bool("login", true, "log in automatically if the scope requests a username")
	username := fs.String("username", "root", "username for the passwordless scope console")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *list {
		ports, err := serial.GetPortsList()
		for _, p := range ports {
			fmt.Println(p)
		}
		return err
	}
	if *portName == "" {
		return errors.New("select the oscilloscope with -port; use -list to see serial ports")
	}
	if *frames < 0 || *frames > 10000 || *seconds < 0 || *seconds > 600 {
		return errors.New("-frames must be 0–10000 and -seconds must be 0–600")
	}
	if *receiverTimeout < 1 || *receiverTimeout > 600 {
		return errors.New("-receiver-timeout must be 1–600 seconds")
	}
	if *gzipLevel < 1 || *gzipLevel > 9 {
		return errors.New("-gzip-level must be 1–9")
	}
	user := ""
	if *login {
		user = *username
		if user == "" || len(user) > 32 || strings.ContainsFunc(user, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
		}) {
			return errors.New("invalid -username")
		}
	}

	startCapture := func(ctx context.Context, publish func(int, []byte) error) error {
		return capture(ctx, *portName, user, *frames, *seconds, *receiverTimeout, *gzipLevel, *fullFrames, *stats, publish)
	}
	if *web {
		if *listen == "" {
			return errors.New("-listen must be a host:port address")
		}
		return serveViewer(ctx, *listen, *swap, startCapture)
	}
	if err := os.MkdirAll(*out, 0755); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(*out, "run-")
	if err != nil {
		return err
	}
	fmt.Printf("Saving frames under %s\n", dir)
	return startCapture(ctx, func(i int, raw []byte) error {
		return savePNG(dir, i, raw, *swap)
	})
}

func capture(ctx context.Context, portName, user string, frames, seconds, receiverTimeout, gzipLevel int, fullFrames, stats bool, publish func(int, []byte) error) error {
	port, err := serial.Open(portName, &serial.Mode{BaudRate: 115200})
	if err != nil {
		return fmt.Errorf("open %s: %w", portName, err)
	}
	defer port.Close()
	if err := port.SetReadTimeout(250 * time.Millisecond); err != nil {
		return err
	}
	source := &serialReader{port: port, ctx: ctx}
	reader := bufio.NewReaderSize(source, 8192)
	if err := prepareConsole(ctx, port, source, reader, user); err != nil {
		return err
	}

	// 80 random bits keep sessions distinct without repeating a long tag on the wire.
	tag := "DSO-" + rand.Text()[:16]
	start := time.Now()
	if err := uploadScopeScript(ctx, port, source, reader, tag); err != nil {
		return err
	}
	streamStart, streamBytes := time.Now(), source.bytes
	cmd := scopeCommand(tag, frames, seconds, receiverTimeout, gzipLevel, fullFrames, "/dev/fb0", "/sys/class/graphics/fb0", "/proc/uptime")
	if err := writeConsole(port, cmd); err != nil {
		return err
	}
	startup, cancelStartup := context.WithTimeout(ctx, 3*time.Second)
	defer cancelStartup()
	streamCtx := ctx
	cancelStream := func() {}
	defer func() { cancelStream() }()
	cancelRead := func() {}
	defer func() { cancelRead() }()
	resetReadDeadline := func() {
		cancelRead()
		source.ctx, cancelRead = context.WithTimeout(streamCtx, time.Duration(receiverTimeout+2)*time.Second)
	}
	source.ctx = startup
	n, reused, err := receive(reader, tag, frames, func() {
		if seconds > 0 {
			streamCtx, cancelStream = context.WithTimeout(ctx, time.Duration(seconds+2)*time.Second)
		}
		cancelStartup()
	}, func(n int) error {
		resetReadDeadline()
		return requestFrame(source.ctx, port, tag, n)
	}, publish)
	elapsed := time.Since(start)
	fmt.Printf("Captured %d frame(s) in %.2fs (%.2f frames/s)\n", n, elapsed.Seconds(), float64(n)/elapsed.Seconds())
	if stats {
		stream := time.Since(streamStart).Seconds()
		fmt.Printf("Upload %.2fs; stream %.2fs (%.2f frames/s), %d serial bytes read, %d unchanged frames reused\n", streamStart.Sub(start).Seconds(), stream, float64(n)/stream, source.bytes-streamBytes, reused)
	}
	return err
}

func requestFrame(ctx context.Context, w io.Writer, tag string, n int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// This is a shell comment even if the request arrives after capture exits.
	line := fmt.Sprintf("# %s NEXT %d\n", tag, n)
	written, err := io.WriteString(w, line)
	if err == nil && written != len(line) {
		return io.ErrShortWrite
	}
	return err
}

func writeConsole(w io.Writer, command string) error {
	s := command + "\r"
	n, err := io.WriteString(w, s)
	if err == nil && n != len(s) {
		err = io.ErrShortWrite
	}
	return err
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
