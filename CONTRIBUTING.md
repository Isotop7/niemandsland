# Contributing

Contributions are welcome: bug reports, hardware reports and code.

## Issues

- **Bug report**: fill the bug template. Include trainer model, firmware
  version, browser and the exported *Bluetooth data* log. Keep the log local
  if it contains your device names or addresses.
- **Hardware report**: say which trainer works and what does not. The same
  template covers it.
- **Feature request**: say what job you are trying to do and what the app
  lacks today.

Search the existing issues before opening a new one.

## Pull requests

1. Open an issue first for anything larger than a typo or a small fix.
2. Branch from `main`, one topic per branch.
3. Run the checks before you push:

   ```sh
   task check       # gofmt, go vet, golangci-lint, govulncheck, ESLint
   task test        # go test ./...
   task test:js     # node --test web/static/js/*.test.js
   task e2e         # browser test, needed for layout and browser changes
   ```

   The README explains the requirements (Go 1.27.5, Node 22, Chromium). Docker
   and CI run the same checks.
4. Enable the commit hook once per clone with `task hooks`. It enforces
   Conventional Commits and the semantic version bump in
   `internal/version/version.go` (see [Running](docs/running.md)).
5. Keep the commit message in the imperative: `fix: ...`, `feat: ...`,
   `docs: ...`. English for code, commits, issues and pull requests.
6. Do not edit `.github/workflows` in the same pull request as unrelated
   changes.

## Code conventions

- Go uses the standard library only. No runtime dependencies.
- Server renders HTML and htmx fragments; JavaScript only for what the
  browser must do (Web Bluetooth, live readouts, ride loop, chart cursor,
  map). `AGENTS.md` describes the architecture and the tests.
- New colours go into the token blocks in `web/static/css/app.css`, never
  into a single rule, so both themes stay in step.
- Tests never reach the network. Use `httptest` fakes for BRouter and Photon
  and the simulated devices in `e2e/mock-bluetooth.js`.

## Security

Do not open a public issue for a vulnerability. Report it privately through
GitHub (see [SECURITY.md](SECURITY.md)).

## Code of Conduct

By participating you agree to follow the
[Code of Conduct](CODE_OF_CONDUCT.md).
