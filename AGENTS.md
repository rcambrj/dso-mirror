# Overrides

You are permitted to execute as `root` on any hantek dso2000 series device

# Scope rules

- Never change the scope's startup behavior. Do not edit startup scripts, boot configuration, or service definitions, or register anything to launch automatically.
- All runtime changes made for this project must revert on reboot. Files may be saved to disk only if no startup process references them. Prefer `/tmp` for the streamer when it is writable and executable.
- Use the already-installed USB console mod. Launch the streamer on demand from the Go CLI. Live mode runs only while the CLI keeps requesting frames; snapshot mode exits after one frame. If the streamer does not release the console, rebooting is acceptable for the PoC.
- For hardware smoke tests, start with one frame and a three-second receiver timeout (`-snapshot waveform.png -receiver-timeout 3`). Use longer runs only after a frame saves successfully.
- Require a fresh host request before streaming each frame. The session-long native helper bounds both the wait for a request and the frame transfer, including blocked console writes.
- Send the initial frame and subsequent pixel changes only. Acknowledge identical snapshots without encoding or sending an image. Keep the transport lossless and number delivered frames consecutively. Use `-stats` for production throughput and benchmark on the same display contents.
- Support only the existing DSO2D15 firmware with the installed USB console mod. Verify that `uudecode -o -` accepts `begin-base64` before uploading. Keep upload lines below the BusyBox line-editor limit, counting shell quoting and the terminator, and wait for an acknowledgement before sending the next line.
- The native encoder is the only capture method. Build `frame-arm` for ARMv5TE soft-float with `go generate ./...` and embed it in `dso-mirror`. Upload it only for the current capture. Keep the helper in the streamer's temporary directory; it writes base64 directly to the console.
- Keep the browser viewer host-side. Default to `127.0.0.1:37620` and do not write live frames to disk. `-snapshot PATH` uses the same USB capture to save one PNG and exit. For a viewer smoke test, check that `/frame.png` returns an 800 × 480 PNG.
- When comparing viewer throughput, benchmark with `-stats`. CLI timings stop at server-side publish; browser delivery, decode, and paint are separate. The browser long-polls for changes; plain `/frame.png` requests return immediately.
- Front-panel control defaults on for loopback live viewers. Non-loopback viewers and `-control=false` are read-only. Send only validated front-panel key taps through the existing session helper; do not expose shell commands or change capture ownership.

## Development tooling

- Keep the package and its sources in `packages/dso-mirror/`. Blueprint's root `package.nix` aliases it as the default. `nix build` generates the embedded helper and runs the host tests.
- Verify release packaging changes locally: lint `.github/workflows/release.yml` with `actionlint`, evaluate the matrix with `nix flake show --all-systems`, and build, archive, extract, and run `dso-mirror -list` for each target the local machine can run. Report which targets were only evaluated.
- After changing `packages/dso-mirror/go.mod` or `go.sum`, or if Nix reports a Go vendor hash mismatch, verify `vendorHash` before finishing. Temporarily set it to `pkgs.lib.fakeHash` in `packages/dso-mirror/default.nix`, run `nix build .#dso-mirror`, then save the `got:` hash from Nix's mismatch output in `default.nix`. Rerun the build with the saved hash and require it to pass.
- Add development tools to `devshell.nix` in the existing Numtide Blueprint flake. Run host tests with `nix develop path:. --command sh -c 'cd packages/dso-mirror && go generate ./... && go test -timeout 5s ./...'`.
- Update `README.md` and this file alongside changes to CLI usage, verification, or scope constraints.
