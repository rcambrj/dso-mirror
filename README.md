# Hantek DSO2000 USB screen capture

`dso-mirror` is a Go CLI that captures the front-panel display of a Hantek DSO2000-series oscilloscope and saves numbered PNGs. It requires the already-installed USB console mod, which exposes a shell over CDC-ACM. See [USB latency notes](../dso2000-usb-latency.md) for the stock USB baseline; this tool captures screen images rather than waveform samples.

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

## How it works

The host launches an on-demand shell command that reads `/dev/fb0`. The PoC expects an 800 × 480 little-endian RGB565 display with 1600-byte rows and no panning; it checks the framebuffer metadata before capture. Inspired by [dsomod's live-screen compression](https://raw.githubusercontent.com/smhgzll/hantek_dso2000_custom_firmware/main/workspace/custom_fw/src/dsomod/web.c), the scope gzips each frame before encoding it with `uuencode -m` or `base64`. The base64 layer lets the serial TTY carry the compressed bytes without changing its settings. A shell watchdog bounds each transfer, and temporary pipes are removed when the streamer exits.

There are no scope-side files to install and no startup changes. The streamer stops at the frame or time limit and normally returns to the shell. If interrupted from the host, allow the scope-side time limit to expire before connecting again. If the console remains stuck, reboot the scope. See [AGENTS.md](AGENTS.md) for the device rules.

## Verification

```sh
nix develop path:. --command go test ./...
```

The tests exercise the shell streamer against a simulated framebuffer and decode the resulting PNG. For the DSO2D15 hardware check, compare the captures against the panel, record the saved-frame rate with a longer run, verify the shell returns after capture, and verify normal startup after reboot.
