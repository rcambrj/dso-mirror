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

func scopeCommand(tag string, snapshot bool, receiverTimeout int, fb, info string) string {
	mode := 0
	if snapshot {
		mode = 1
	}
	return fmt.Sprintf(`sh -c "$(printf '%%b' "$dso_script")" dso-mirror %s %d %d %s %s; unset dso_script`,
		shellQuote(tag), mode, receiverTimeout, shellQuote(fb), shellQuote(info))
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
	receiverTimeout := fs.Int("receiver-timeout", 5, "seconds to wait for a frame request or transfer (1–600)")
	stats := fs.Bool("stats", false, "report startup and capture timings and serial bytes")
	snapshot := fs.String("snapshot", "", "save one PNG to this path and exit")
	listen := fs.String("listen", "127.0.0.1:37620", "HTTP listen address for the live viewer")
	control := fs.Bool("control", true, "enable front-panel control for loopback live viewing; use -control=false for read-only mode")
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
	if *receiverTimeout < 1 || *receiverTimeout > 600 {
		return errors.New("-receiver-timeout must be 1–600 seconds")
	}
	if *snapshot == "" && *listen == "" {
		return errors.New("-listen must be a host:port address")
	}
	controlAvailable := *snapshot == "" && loopbackAddress(*listen)
	if *control && !controlAvailable {
		var explicit bool
		fs.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == "control" })
		if explicit {
			return errors.New("-control requires a loopback -listen address and live viewer mode")
		}
	}
	var keys chan panelRequest
	if *control && controlAvailable {
		keys = make(chan panelRequest, 8)
	}
	if err := validateNativeHelper(nativeHelper); err != nil {
		return fmt.Errorf("invalid embedded frame-arm (run go generate and rebuild): %w", err)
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

	if *snapshot == "" {
		return serveViewer(ctx, *listen, *swap, keys, func(ctx context.Context, publish frameOutput) error {
			return capture(ctx, *portName, user, false, *receiverTimeout, *stats, keys, publish)
		})
	}
	return capture(ctx, *portName, user, true, *receiverTimeout, *stats, nil, func(_ int, raw []byte, _ time.Time) error {
		if err := savePNG(*snapshot, raw, *swap); err != nil {
			return err
		}
		fmt.Printf("Saved snapshot to %s\n", *snapshot)
		return nil
	})
}

func capture(ctx context.Context, portName, user string, snapshot bool, receiverTimeout int, stats bool, keys <-chan panelRequest, publish frameOutput) error {
	openStart := time.Now()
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
	if err := checkUUDecode(ctx, port, source, reader, tag); err != nil {
		return fmt.Errorf("check scope uudecode: %w", err)
	}
	script, err := embedNativeHelper(nativeHelper, scopeScript)
	if err != nil {
		return err
	}
	if err := uploadScopeScript(ctx, port, source, reader, tag, script); err != nil {
		return err
	}
	streamStart, streamBytes := time.Now(), source.bytes
	cmd := scopeCommand(tag, snapshot, receiverTimeout, "/dev/fb0", "/sys/class/graphics/fb0")
	if err := writeConsole(port, cmd); err != nil {
		return err
	}
	startup, cancelStartup := context.WithTimeout(ctx, 3*time.Second)
	defer cancelStartup()
	cancelRead := func() {}
	defer func() { cancelRead() }()
	resetReadDeadline := func() {
		cancelRead()
		source.ctx, cancelRead = context.WithTimeout(ctx, time.Duration(receiverTimeout+2)*time.Second)
	}
	source.ctx = startup
	var timing *frameTiming
	if stats {
		timing = &frameTiming{}
	}
	var ready time.Time
	n, err := receive(reader, tag, snapshot, func() {
		ready = time.Now()
		cancelStartup()
	}, func(n int) error {
		resetReadDeadline()
		select {
		case key := <-keys:
			if key.ctx.Err() == nil {
				accepted, err := sendPanelKey(port, reader, tag, key.code, key.count)
				key.result <- accepted && err == nil
				if err != nil {
					return fmt.Errorf("send front-panel key: %w", err)
				}
			}
		default:
		}
		return requestFrame(source.ctx, port, tag, n)
	}, publish, timing)
	elapsed := time.Since(start)
	fmt.Printf("Captured %d frame(s) in %.2fs (%.2f frames/s)\n", n, elapsed.Seconds(), float64(n)/elapsed.Seconds())
	if timing != nil {
		stream := time.Since(streamStart).Seconds()
		fmt.Printf("Console %.3fs; upload %.3fs; stream %.3fs (%.2f frames/s), %d serial bytes read\n", start.Sub(openStart).Seconds(), streamStart.Sub(start).Seconds(), stream, float64(n)/stream, source.bytes-streamBytes)
		if !ready.IsZero() {
			fmt.Printf("Launch to READY %.3fs\n", ready.Sub(streamStart).Seconds())
		}
		timing.report(n)
	}
	return err
}

func sendPanelKey(w io.Writer, reader *bufio.Reader, tag string, code, count int) (bool, error) {
	if err := writeConsole(w, fmt.Sprintf("# %s KEY %d %d", tag, code, count)); err != nil {
		return false, err
	}
	for {
		line, err := reader.ReadSlice('\n')
		if err != nil {
			return false, err
		}
		switch strings.TrimRight(string(line), "\r\n") {
		case tag + " KEY OK":
			return true, nil
		case tag + " KEY ERROR":
			return false, nil
		}
	}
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
