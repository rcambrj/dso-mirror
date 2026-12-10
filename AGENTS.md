# Overrides

You are permitted to execute as `root` on any hantek dso2000 series device

# Scope rules

- Never change the scope's startup behavior. Do not edit startup scripts, boot configuration, or service definitions, or register anything to launch automatically.
- All runtime changes made for this project must revert on reboot. Files may be saved to disk only if no startup process references them. Prefer `/tmp` for the streamer when it is writable and executable.
- Use the already-installed USB console mod. Launch the streamer on demand from the Go CLI. Session limits are optional; the streamer may run indefinitely only while the CLI keeps requesting frames. If the streamer does not release the console, rebooting is acceptable for the PoC.
- Scope access is limited to the authorized Hantek device. Have the operator perform steps that require root.
- For hardware smoke tests, start with one frame and a three-second capture limit (`-frames 1 -seconds 3`). Use longer runs only after a frame saves successfully.
- Require a fresh host request before streaming each frame. The session-long native helper bounds both the wait for a request and the frame transfer, including blocked console writes.
- Send the initial frame and subsequent pixel changes only. Acknowledge identical snapshots without encoding or sending an image. Keep the transport lossless and number delivered frames consecutively. Use `-stats` for production throughput and benchmark on the same display contents.
- Keep streamer upload lines below the BusyBox line-editor limit, counting shell quoting and the terminator. Wait for an acknowledgement before sending the next line. Verify codec availability on the scope before relying on it.
- The native encoder is the only capture method. Build `frame-arm` for ARMv5TE soft-float beside `dso-mirror` and upload it only for the current capture. Keep the helper in the streamer's temporary directory; it writes base64 directly to the console.
- Keep the browser viewer read-only and host-side. Default to `127.0.0.1:37620` and do not write live frames to disk. `-snapshot PATH` uses the same USB capture to save one PNG and exit. For a capped viewer smoke test, check that `/frame.png` returns an 800 × 480 PNG and the viewer keeps the final frame after the serial port is released.
- When comparing viewer throughput, benchmark with `-stats`. CLI timings stop at server-side publish; browser polling, decode, and paint are separate.

## Development tooling

- Add development tools to `devshell.nix` in the existing Numtide Blueprint flake. Run host tests with `nix develop path:. --command go test -timeout 5s ./...`.
- Update `README.md` and this file alongside changes to CLI usage, verification, or scope constraints.
