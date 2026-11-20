# Publishing on GitHub (maintainer guide)

Step-by-step guide to publishing this repository and its binary releases.

## 1. Final check before the first push

Make sure nothing private is in the tree:

```sh
# files that must never be committed (all covered by .gitignore)
ls rover/scripts/agent.env rover/scripts/ca.pem server/.env server/data dist third_party 2>/dev/null

# search for personal data: your domain, IPs, device id, tokens, passwords
grep -rniE "synology\.me|192\.168\.[0-9]+\.[0-9]+|frodobot_[a-z0-9]{6}|token=|password=" \
  --exclude-dir=.git --exclude-dir=vendor . | grep -vE "example|CHANGE_ME|192\.168\.11\.1\b"
```

The only IP that should appear is `192.168.11.1` (the rover's own hotspot address, identical on all units).

Also do **not** publish:

* decompiled or disassembled vendor code, firmware images or extracted binaries,
* credentials or keys found in the stock firmware,
* your `discover.txt` or logs (they contain your device id and network details).

## 2. Create the repository

On GitHub: **New repository** → name e.g. `rover-private` → *Public* → **do not** add a README, license or
.gitignore (they are already here).

```sh
cd rover-private-EN
git init -b main
git add .
git status                     # review the list once more
git commit -m "Initial public release"
git remote add origin https://github.com/<your-user>/rover-private.git
git push -u origin main
```

With the GitHub CLI instead: `gh repo create rover-private --public --source . --push`.

## 3. Repository settings

* **About** (gear icon on the repo page): description *"Private self-hosted control stack for the
  EarthRover Mini+ – no Agora, no vendor cloud"*, topics `robotics`, `rover`, `frodobots`, `earthrover`,
  `self-hosted`, `webcodecs`, `rockchip`, `rv1106`.
* **Settings → General → Features:** enable *Issues*; optionally *Discussions* for questions.
* **Settings → Code security:** enable *Private vulnerability reporting* (used by `SECURITY.md`) and
  *Secret scanning*.
* **Settings → Actions → General:** allow actions; the CI workflow runs on every push and pull request.
* Optionally protect `main` (**Settings → Branches**) to require the CI check before merging.

## 4. Publish a release with binaries

Users without a cross toolchain need prebuilt `roveragent` and `camstream`.

```sh
sh tools/build_release.sh          # -> dist/roveragent, dist/camstream, dist/SHA256SUMS
git tag -a v1.0.0 -m "v1.0.0"
git push origin v1.0.0
```

Then on GitHub: **Releases → Draft a new release** → choose the tag → title `v1.0.0` → paste the relevant part
of `CHANGELOG.md` → attach `dist/roveragent`, `dist/camstream` and `dist/SHA256SUMS` → **Publish release**.

With the GitHub CLI:

```sh
gh release create v1.0.0 dist/roveragent dist/camstream dist/SHA256SUMS \
  --title "v1.0.0" --notes-file CHANGELOG.md
```

The CI workflow also uploads a `roveragent` build as a workflow artifact on every push; camstream must be
built locally because it needs the vendor SDK and toolchain.

## 5. Updating

1. Change code, update `CHANGELOG.md` (move items from *Unreleased* to a new version).
2. Commit and push; check that CI is green.
3. Build, tag and release as above (`v1.0.1`, `v1.1.0`, … – semantic versioning).

## 6. Licence and trademarks

* The project is MIT-licensed (`LICENSE`). Change the copyright line to your name if you prefer.
* Leaflet is bundled under its own BSD-2-Clause licence (`server/static/vendor/LEAFLET-LICENSE`).
* Keep the non-affiliation notice in the README; use "FrodoBots"/"EarthRover" only to describe compatible
  hardware, not as the project name or logo.
