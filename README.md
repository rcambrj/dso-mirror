# Hantek DSO2000 USB screen capture

`dso-mirror` is a Go CLI that captures the front-panel display of a Hantek DSO2000-series oscilloscope and saves numbered PNGs or displays the latest frame in a browser. It requires the already-installed USB console mod, which exposes a shell over CDC-ACM. See [USB latency notes](../dso2000-usb-latency.md) for the stock USB baseline; this tool captures screen images rather than waveform samples.

## Build and run

```sh
nix develop path:.
go build -o dso-mirror .
./dso-mirror -list
./dso-mirror -port /dev/cu.usbmodem21201 -frames 1 -seconds 3
```

Choose the scope's port (`/dev/cu.usbmodem…` on macOS, `/dev/ttyACM…` on Linux, or `COM…` on Windows). Close other serial tools before opening the port. At the scope's login prompt, the CLI sends `root` by default; override it with `-username NAME`. Use `-login=false` to require an already-open shell.

Capture runs until you press Ctrl+C by default. Set `-frames N` or `-seconds N` to stop automatically; `0` disables either limit. Each file-mode run writes numbered PNGs to its own directory under `captures/` (change the parent with `-out`). If the colors are reversed compared with the scope, pass `-swap-rb=false`.

If the streamer doesn't start within three seconds of launch, the CLI reports the last console output as `console tail`. Include that text when reporting a startup failure. If the shell is waiting at a continuation prompt (`> `), return it to its main prompt or reboot the scope before retrying.

## Browser viewer

```sh
./dso-mirror -port /dev/cu.usbmodem21201 -web
```

Open <http://127.0.0.1:37620/>. The viewer shows the latest available frame as it arrives, without writing PNGs to disk. If you set a frame or time limit, the CLI releases the serial port when capture ends and keeps the last image available until you press Ctrl+C. The latest image is also available directly at `/frame.png` (HTTP 204 until the first frame).

Use `-listen 127.0.0.1:8081` to choose another port. The viewer uses plain HTTP without authentication; keep it on loopback unless you intend to share the scope display on a trusted network.

## Capture performance

Use `-stats` to see script upload time, stream rate, serial bytes read, and the number of unchanged frames reused. The scope compares consecutive snapshots byte for byte and sends a short marker if they are identical. File mode still writes one numbered PNG per requested frame. Use `-full-frames` to send every framebuffer over USB, or `-gzip-level 1` through `-gzip-level 9` to experiment with changed-frame compression.

On a DSO2D15 with a stationary display, a 12-frame run took **12.68 s** including startup, down from **15.87 s** before the optimization. With the new CLI, reuse cut serial input from **243 KB to 21 KB** compared with `-full-frames`. Changed frames still need a full transfer: gzip level 9 reduced the serial bytes per full frame by about 39% on the test screen, but was over three times slower than level 1, so level 1 remains the default. These rates depend on the display contents.

## How it works

The host launches an on-demand shell command that reads `/dev/fb0`. The PoC expects an 800 × 480 little-endian RGB565 display with 1600-byte rows and no panning; it checks the framebuffer metadata before capture. Inspired by [dsomod's live-screen compression](https://raw.githubusercontent.com/smhgzll/hantek_dso2000_custom_firmware/main/workspace/custom_fw/src/dsomod/web.c), the scope skips sending unchanged pixel data and gzips changed frames before encoding them with `uuencode -m` or `base64`. The base64 layer lets the serial TTY carry the compressed bytes without changing its settings. A shell watchdog bounds each transfer, and temporary snapshots and pipes are removed when the streamer exits.

There are no scope-side files to install and no startup changes. The CLI requests one frame at a time. If the CLI quits or stops responding, the streamer returns to the shell after `-receiver-timeout` seconds (default `5`), or sooner if the overall `-seconds` limit expires. The same timeout caps a stalled frame transfer; raise it if your connection needs longer per frame. After interrupting capture, allow that timeout before reconnecting. In web mode the CLI is the receiver, so closing the browser tab does not stop capture. If the console remains stuck, reboot the scope. See [AGENTS.md](AGENTS.md) for the device rules.

## Verification

```sh
nix develop path:. --command go test -timeout 5s ./...
```

The tests exercise the shell streamer against a simulated framebuffer and verify that the viewer serves the latest PNG. For the DSO2D15 hardware check, start with `-frames 1 -seconds 3`, compare the capture with the panel, and verify the shell returns after capture. In web mode, check that the final frame remains available after capture ends.
