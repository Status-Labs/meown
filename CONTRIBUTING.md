# Contributing

Bug reports and pull requests are welcome. For a larger change, open an issue first so we can
agree on the approach.

1. Set up a local server as described in the [README](README.md#run-locally).
2. Make the change. Add a test when it touches sign-in, permissions, data integrity or signing.
3. Run `make check` (needs `make db`, Node.js, `jq` and Google Chrome; set `CHROME` for another
   Chromium). `scripts/check.sh server`, `desktop` or `web` runs one part.

Keep it fast and small: the web client has a size budget that the build enforces.

Contributions are licensed under [AGPL-3.0](LICENSE), like the rest of the project.
