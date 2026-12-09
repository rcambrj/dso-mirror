# Scope rules

- Never change the scope's startup behavior. Do not edit startup scripts, boot configuration, or service definitions, or register anything to launch automatically.
- All runtime changes made for this project must revert on reboot. Files may be saved to disk only if no startup process references them. Prefer `/tmp` for the streamer when it is writable and executable.
- Use the already-installed USB console mod. Launch the streamer on demand from the Go CLI and give it a frame limit and a runtime limit. If the streamer does not release the console, rebooting is acceptable for the PoC.
- Scope access is limited to the authorized Hantek device. Have the operator perform steps that require root.
