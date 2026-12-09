# Hantek DSO2000 USB screen capture

Proof-of-concept plan: build a Go CLI that captures the front-panel display of a Hantek DSO2000-series oscilloscope and saves numbered PNGs to a local directory. Test first on the DSO2D15 with the USB console mod already installed. The mod provides a shell over CDC-ACM; it does not stream images by itself. See [USB latency notes](../dso2000-usb-latency.md) for the stock USB baseline.

## Plan

1. **Find the display source.** Identify the framebuffer or other readable display source. Verify the visible dimensions, row stride, pixel format, and whether it contains the full front panel. Check the scope CPU and available tools before choosing how to build the helper. Have the operator run any checks that require root.
2. **Build a scope-side streamer.** Stage the helper in `/tmp` if it is writable and executable. Read the display and write length-prefixed frames to the CDC-ACM console. Bound each run by frame count and elapsed time so the helper normally exits and returns control to the shell.
3. **Build the host CLI.** Open the selected serial port, handle the console prompt, and start the helper automatically. Separate shell output from framed image data, validate each complete frame, and save it as a numbered PNG in the chosen directory.
4. **Verify on the DSO2D15.** Compare saved PNGs with the front panel, measure the sustained saved-frame rate, and confirm the shell returns after a bounded run. Reboot once to verify normal startup and that streaming does not resume. Reboot is also the PoC fallback if the streamer does not release the console.

All scope-side runtime changes must revert on reboot. See [AGENTS.md](AGENTS.md) for the device rules.
