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

Each run gets its own directory under `captures/` (change the parent with `-out`). Files are named `frame-00001.png`, `frame-00002.png`, and so on. The tool reports the number saved and the end-to-end rate. If the colors are reversed compared with the scope, pass `-swap-rb=false`.

If the streamer doesn't start within three seconds of launch, the CLI reports the last console output as `console tail`. Include that text when reporting a startup failure. If the shell is waiting at a continuation prompt (`> `), return it to its main prompt or reboot the scope before retrying.

## Browser viewer

```sh
./dso-mirror -port /dev/cu.usbmodem21201 -web -frames 60 -seconds 90
```

Open <http://127.0.0.1:37620/>. The viewer shows the latest available frame as it arrives, without writing PNGs to disk. When the single capture reaches its frame or time limit, the CLI releases the serial port and keeps the last image available until you press Ctrl+C. The latest image is also available directly at `/frame.png` (HTTP 204 until the first frame).

Use `-listen 127.0.0.1:8081` to choose another port. The viewer uses plain HTTP without authentication; keep it on loopback unless you intend to share the scope display on a trusted network.

## How it works

The host launches an on-demand shell command that reads `/dev/fb0`. The PoC expects an 800 × 480 little-endian RGB565 display with 1600-byte rows and no panning; it checks the framebuffer metadata before capture. Inspired by [dsomod's live-screen compression](https://raw.githubusercontent.com/smhgzll/hantek_dso2000_custom_firmware/main/workspace/custom_fw/src/dsomod/web.c), the scope gzips each frame before encoding it with `uuencode -m` or `base64`. The base64 layer lets the serial TTY carry the compressed bytes without changing its settings. A shell watchdog bounds each transfer, and temporary pipes are removed when the streamer exits.

There are no scope-side files to install and no startup changes. The CLI requests one frame at a time. If the CLI quits or stops responding, the streamer returns to the shell after `-receiver-timeout` seconds (default `5`), or sooner if the overall `-seconds` limit expires. The same timeout caps a stalled frame transfer; raise it if your connection needs longer per frame. After interrupting capture, allow that timeout before reconnecting. In web mode the CLI is the receiver, so closing the browser tab does not stop capture. If the console remains stuck, reboot the scope. See [AGENTS.md](AGENTS.md) for the device rules.

## Verification

```sh
nix develop path:. --command go test -timeout 5s ./...
```

The tests exercise the shell streamer against a simulated framebuffer and verify that the viewer serves the latest PNG. For the DSO2D15 hardware check, start with `-frames 1 -seconds 3`, compare the capture with the panel, and verify the shell returns after capture. In web mode, check that the final frame remains available after capture ends.
