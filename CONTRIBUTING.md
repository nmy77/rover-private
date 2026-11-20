# Contributing

Contributions are welcome – bug reports, hardware findings, fixes and features.

* **Issues:** describe the rover hardware/firmware version, your server setup and include relevant log
  lines (`/tmp/roveragent.log`, server log). Remove tokens, domains, device ids and IP addresses first.
* **Pull requests:** keep them focused; run the checks below; update the docs and `CHANGELOG.md`
  (*Unreleased*) when behaviour changes.
* **Never commit** vendor SDKs, toolchains, firmware images, decompiled vendor code or credentials.

Checks:

```sh
cd rover/agent && go vet ./... && go test ./...
python -m py_compile server/app.py
node --check server/static/app.js
# end-to-end with the simulator: see docs/building.md
```

Style: Go `gofmt`; C as in `camstream.c` (C99, 4 spaces); Python PEP 8-ish; plain JavaScript without a build
step. All code, comments and UI text in English.
