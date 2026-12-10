# Hantek DSO2000 USB screen capture

`dso-mirror` is a Go CLI that mirrors the front-panel display of a Hantek DSO2000-series oscilloscope in a browser and can save a single PNG on demand. It requires the already-installed USB console mod, which exposes a shell over CDC-ACM.

## Build and run

```sh
nix develop path:.
sh native/build.sh frame-arm
go build -o dso-mirror .
./dso-mirror -list
./dso-mirror -port /dev/cu.usbmodem21201 -frames 1 -seconds 3
```

Keep `frame-arm` beside `dso-mirror`. Both live viewing and single snapshots use it automatically. Choose the scope's port (`/dev/cu.usbmodem…` on macOS, `/dev/ttyACM…` on Linux, or `COM…` on Windows). Close other serial tools before opening the port. At the scope's login prompt, the CLI sends `root` by default; override it with `-username NAME`. Use `-login=false` to require an already-open shell.

Live capture runs until you press Ctrl+C by default. Set `-frames N` or `-seconds N` to stop capture automatically; `0` disables either limit. The live viewer keeps the latest frame in memory. If the colors are reversed compared with the scope, pass `-swap-rb=false`.

Both modes capture the first image, then deliver a new frame only when the pixels differ from the last delivered image. The scope acknowledges unchanged snapshots without compressing or sending an image. There is no fixed FPS cap. `-frames N` counts delivered images, so use `-seconds` to bound a capture of a static display.

At the `-seconds` cutoff, the scope stops accepting requests and finishes any frame already in progress, subject to `-receiver-timeout`.

If the streamer doesn't start within three seconds of launch, the CLI reports the last console output as `console tail`. Include that text when reporting a startup failure. If the shell is waiting at a continuation prompt (`> `), return it to its main prompt or reboot the scope before retrying.

## Browser viewer

```sh
./dso-mirror -port /dev/cu.usbmodem21201
```

Open <http://127.0.0.1:37620/>. The viewer shows the latest available frame as it arrives, without writing PNGs to disk. If you set a frame or time limit, the CLI releases the serial port when capture ends and keeps the last image available until you press Ctrl+C. The latest image is also available directly at `/frame.png` (HTTP 204 until the first frame).

Use `-listen 127.0.0.1:8081` to choose another port. The viewer uses plain HTTP without authentication; keep it on loopback unless you intend to share the scope display on a trusted network.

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

Use `-stats` for startup times, delivered FPS, skipped snapshots, serial bytes and mean per-frame timing (request-to-reply, base64 decode, inflate and run expansion, and output). After the one-frame smoke test, benchmark viewer throughput with:

```sh
./dso-mirror -port /dev/cu.usbmodem21201 -stats -frames 8 -seconds 30
```

An eight-frame DSO2D15 web benchmark with a live trace measured **1.41 fps** and **617 ms** mean request-to-reply with the native encoder, versus **0.86 fps** and **1,111 ms** with the former shell encoder. Publishing each PNG took about **6 ms**. The browser polls 100 ms after each completed request; browser polling, decode, and paint aren't included in CLI stats.

Matching whole RGB565 runs and precomputing the fixed-Huffman codes reduced mean request-to-reply from **600 to 575 ms** in a pair of 12-frame DSO2D15 file captures. Stream throughput rose from **1.51 to 1.57 fps**, and upload stayed near **3.31 s**. The live trace varied between runs; synthetic round-trip tests still reconstruct the original pixels exactly.

Writing base64 directly from the helper reached **2.14 fps** and **405 ms** mean request-to-reply in a 12-frame file capture. The run took **9.22 s** including **3.62 s** of upload and read **207,198 serial bytes**. This was a separate run from the 1.57 fps benchmark, so display contents may differ.

Moving frame markers and the transfer deadline into the helper reached **2.46 fps** and **346 ms** mean request-to-reply in a later 12-frame capture (**8.65 s** total, **257,400 serial bytes**). These runs were not on identical framebuffer contents.

Keeping the helper and framebuffer mapping alive across requests reached **2.87 fps** and **292 ms** mean request-to-reply (**8.63 s** total, including **4.44 s** upload). This 12-frame run read **257,658 serial bytes**, close to the previous benchmark, though the live trace may have varied.

Reading two RGB565 pixels per aligned framebuffer load raised streaming throughput from **3.17 to 4.47 fps** in back-to-back 24-frame DSO2D15 file captures. Mean request-to-reply fell from **282 to 191 ms**, and total time fell from **11.95 to 9.74 s**, with upload near **4.4 s** in both runs. The live trace could vary, but the two runs transferred nearly the same number of serial bytes (516 KB and 515 KB).

Checking uniform spans eight pixels at a time and shortening DEFLATE match encoding raised throughput from **5.01 to 5.53 fps** in a later pair of 24-frame file captures. Mean request-to-reply fell from **165 to 146 ms**. Total time went from **9.04 to 8.89 s** because upload increased from **4.25 to 4.55 s**. The live trace could vary; the runs read approximately **445 KB and 443 KB** respectively.

Reading each frame request in one batch and widening base64 output lines from 76 to 1,024 columns raised throughput from **5.61 to 5.89 fps** in another pair of 24-frame captures. Mean request-to-reply fell from **143 to 137 ms**. The runs read **444 KB and 434 KB** respectively; the wider lines reduced framing bytes, and the live trace could also vary.

Loading four consecutive framebuffer words with one ARM instruction raised throughput from **5.85 to 8.63 fps** in 24-frame DSO2D15 captures. Mean request-to-reply fell from **137 to 83 ms**, and total time fell from **8.51 to 7.27 s**. Both runs read about **432 KB**; the live trace could vary. A follow-up 60-frame capture saved all 60 PNGs at **9.54 stream fps**.

A temporary read-only probe timed changes to two bands of the waveform directly on the scope, returning only counts over USB. At **200 µs/div** and **4K points** with a **1 kHz square wave**, each band showed **43 update bursts in about 4 seconds** in each of three low-overhead passes (~**10.7 trace updates/s**). This is the visible trace update rate under those settings; it can vary with display and acquisition settings.

Doubling each ARM framebuffer load from eight to sixteen RGB565 pixels raised USB throughput from **9.74 to 10.86 fps** in 60-frame captures. Mean request-to-reply fell from **83.7 to 74.2 ms**, with about **1.08 MB** transferred in each run. A follow-up saved all 120 PNGs at **11.34 stream fps**. USB FPS counts every delivered snapshot, including repeated trace images.

Overlapping host PNG output with the next USB frame raised throughput from **10.73 to 11.61 fps** in 60-frame captures. Request-to-reply stayed near **75 ms**, and both runs transferred about **1.07 MB**. Output stays in order, and capture waits for the final PNG before reporting completion.

With change-driven capture, a 10-second live run delivered **94 frames** and skipped **63 identical snapshots** on the scope. Only the delivered frames carried image data over USB.

## How it works

The host uploads the streamer and `frame-arm` for each session. It probes for `base64 -d` and `uudecode -o -` for compact uploads, with octal escapes as a fallback. The helper maps `/dev/fb0` once per session and encodes each requested frame as lossless RGB565 runs compressed with fixed-Huffman gzip, inspired by [dsomod's live-screen compression](https://raw.githubusercontent.com/smhgzll/hantek_dso2000_custom_firmware/main/workspace/custom_fw/src/dsomod/web.c). The streamer checks for an 800 × 480 little-endian RGB565 display with 1600-byte rows and no panning. The helper bounds the wait for each request and writes frame markers and wrapped base64 directly to the USB console, with a deadline even if a write stalls. The shell removes the temporary helper when the streamer exits. Rebuild both binaries together when updating the capture protocol.

There are no scope-side files to install and no startup changes. The CLI requests one frame at a time. If the CLI quits or stops responding, the streamer waits at most `-receiver-timeout` seconds (default `5`) for its next request, or less if the `-seconds` cutoff comes first. The same timeout caps a stalled frame transfer; raise it if your connection needs longer per frame. After interrupting capture, allow that timeout before reconnecting. In web mode the CLI is the receiver, so closing the browser tab does not stop capture. If the console remains stuck, reboot the scope. See [AGENTS.md](AGENTS.md) for the device rules.

## Verification

```sh
nix develop path:. --command go test -timeout 5s ./...
```

The tests exercise the shell streamer against a simulated framebuffer and verify that the viewer serves the latest PNG. For the DSO2D15 hardware check, start with `-frames 1 -seconds 3`, compare the capture with the panel, and verify the shell returns after capture. In web mode, check that the final frame remains available after capture ends.
