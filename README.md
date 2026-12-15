# Hantek DSO2000 mirror

`dso-mirror` mirrors the front-panel display & controls of a Hantek DSO2000 series oscilloscope in a browser and can save a single PNG on demand. It requires that the oscilloscope be modded with [the USB console mod exposing a shell over CDC-ACM](https://drive.google.com/drive/folders/17_FjyXQ8vsaD5K8ToU_6ASipgmaCOvNJ). Unlike using [the SCPI interface](https://www.hantek.com/uploadpic/hantek/files/20211231/DSO2000%20Series%C2%A0SCPI%C2%A0Programmers%C2%A0Manual.pdf), this approach doesn't lock the knobs and buttons. It takes over the CDC-ACM console to send image data, so this console can't be used for something else at the same time.

![Screenshot](./screenshot.png)

> [!IMPORTANT]
> This repository is entirely made up of LLM slop. I've not vetted the code.

## Getting started

Download `dso-mirror-<system>.tar.gz` for your platform from [GitHub Releases](../../releases). 

```sh
./dso-mirror -list
```

Choose the scope's port from the list (`/dev/cu.usbmodem…` on macOS or `/dev/ttyACM…` on Linux), then follow the [browser viewer](#browser-viewer) or [snapshot](#save-one-snapshot) instructions below. Close other serial tools before opening the port. At the scope's login prompt, the CLI sends `root` by default; override it with `-username NAME`. Use `-login=false` to require an already-open shell.

If the colors are reversed compared with the scope, pass `-swap-rb=false`.

## Browser viewer

```sh
./dso-mirror -port /dev/cu.usbmodem21201
```

Open <http://127.0.0.1:37620/>. The browser waits for the next published frame via HTTP long polling and displays the newest available image. A request returns after 1.5 seconds if nothing changes. The latest image is also available immediately at `/frame.png` (HTTP 204 until the first frame).

Press Ctrl+C to stop the live viewer.

The viewer shows FPS and peak capture latency once a second. Peak latency is the highest USB request-to-PNG publish time among frames the viewer received in the preceding second (browser delivery and rendering are not considered).

The DSO2000 front panel sits beside the live screen on desktop and below it on narrow displays. Front-panel control is enabled by default for the loopback viewer. Open the exact URL printed by the CLI, or pass `-control=false` for read-only viewing. Use the up/down buttons for one step at a time, or drag, scroll, or use the arrow keys to turn a knob. Click a knob with a recessed center to push it.

Use `-listen 127.0.0.1:8080` to choose another port. The viewer uses plain HTTP without authentication; keep it on loopback unless you intend to share the scope display on a trusted network. Non-loopback viewers are read-only.

## Save one snapshot

With the viewer running, download its latest image to attach to an LLM prompt:

```sh
curl -fsS http://127.0.0.1:37620/frame.png -o waveform.png
```

Without the viewer running, capture one image directly to an existing directory and exit:

```sh
./dso-mirror -port /dev/cu.usbmodem21201 -snapshot waveform.png
```

The snapshot is a lossless PNG. An existing file at the chosen path is replaced after the new image is encoded.

## Capture performance

**The scope’s framebuffer sets the ceiling for new frames.** A direct probe on the DSO2D15 measured about **10.7 visible trace updates/s** with a 1 kHz square wave at 200 µs/div and 4K points. That ceiling depends on the scope settings and what’s on screen, capturing with a time/div greater than 1ms reduces the framerate.

- **Startup:** Time to first frame is around **5 seconds**.
- **Live view:** The live web viewer shows about **8 FPS** with a peak latency of roughly **130ms**.

To measure your setup, run with `-stats` for 30–60 seconds and press Ctrl+C. Keep the signal and display settings the same when comparing runs:

```sh
./dso-mirror -port /dev/cu.usbmodem21201 -stats
```

## How it works

Live capture delivers the first image, then delivers a new frame only when the pixels differ from the last delivered image. The scope acknowledges unchanged snapshots without compressing or sending an image. There is no fixed FPS cap.

If the streamer doesn't start within three seconds of launch, the CLI reports the last console output as `console tail`. Include that text when reporting a startup failure. If the shell is waiting at a continuation prompt (`> `), return it to its main prompt or reboot the scope before retrying.

The host verifies `uudecode -o -` with a small `begin-base64` payload, then uploads the embedded streamer and helper for the session using that format. The helper maps `/dev/fb0` once per session and encodes each requested frame as lossless RGB565 runs compressed with fixed-Huffman gzip, inspired by [dsomod's live-screen compression](https://github.com/smhgzll/hantek_dso2000_custom_firmware/blob/6974b9b/workspace/custom_fw/src/dsomod/web.c). The streamer checks for an 800 × 480 little-endian RGB565 display with 1600-byte rows and no panning. The helper bounds the wait for each request and writes frame markers and wrapped base64 directly to the USB console, with a deadline even if a write stalls. The shell removes the temporary helper when the streamer exits.

There are no scope-side files to install and no startup changes. The CLI requests one frame at a time. If the CLI quits or stops responding, the streamer waits at most `-receiver-timeout` seconds (default `5`) for its next request. The same timeout caps a stalled frame transfer; raise it if your connection needs longer per frame. After interrupting capture, allow that timeout before reconnecting. In web mode the CLI is the receiver, so closing the browser tab does not stop capture. If the console remains stuck, reboot the scope. See [AGENTS.md](AGENTS.md) for the device rules.

## Build from source

From the repository root, run:

```sh
nix build
./result/bin/dso-mirror -list
```

Use `./result/bin/dso-mirror` in place of `./dso-mirror` in the examples above. The build compiles and embeds the ARM helper and runs the host test suite.

## Verification

To run the host test suite directly while developing:

```sh
nix develop path:. --command sh -c 'cd packages/dso-mirror && go generate ./... && go test -timeout 5s ./...'
```

The tests exercise the shell streamer against a simulated framebuffer and verify that the viewer serves the latest PNG. For the DSO2D15 hardware check, start with `-snapshot waveform.png -receiver-timeout 3`, compare the capture with the panel, and verify the shell returns after capture. For a live-view test, check that `/frame.png` updates when the display changes.
