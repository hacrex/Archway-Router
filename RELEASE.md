# Archway — Public Release Checklist

Run these steps, in order, to cut a public release. Items marked **[CI]** are
handled by GitHub Actions; everything else needs you.

## Before you start

- [ ] Set `ARCHWAY_REPO=hacrex/Archway-Router` (or your fork) so `archway update` knows where releases live.
- [ ] Review `CHANGELOG.md` and bump the version in your head (the tag is the version).
- [ ] Make sure `main` is green: Go race tests and supply-chain/vulnerability gate pass on CI. Review [license and provenance](docs/LICENSE_AND_PROVENANCE.md).

## Cut the release

1. **Create the release tag.** Everything after this is automated:
   ```sh
   git tag v0.11.0
   git push origin v0.11.0
   ```
   - [CI] `test.yml` runs on `main` (gofmt, vet, race tests on ubuntu/windows/mac).
   - [CI] `release.yml` builds 6 platform archives + checksums, validates license notices and SPDX SBOMs, attests artifacts before the GitHub
     release, and builds/pushes the multi-arch
     Docker image to `ghcr.io/hacrex/archway-router`.

2. **Verify the release.**
   - [ ] GitHub release page exists with all 6 archives + 6 SPDX JSON SBOMs + `checksums.txt`.
   - [ ] `ghcr.io/hacrex/archway-router:v0.11.0` image exists.
   - [ ] Install from the release: `sh scripts/install.sh --from-dir dist` (or point
     users at `https://github.com/hacrex/Archway-Router/releases/latest/download`).

3. **Smoke test the installed binary.**
   - [ ] `archway setup` creates config + env file.
   - [ ] `archway check` validates config.
   - [ ] `archway serve` starts and binds to `127.0.0.1:8787`.
   - [ ] `archway keys create -name hermes` prints a key.
   - [ ] Admin UI loads at `http://127.0.0.1:8787/admin/` with `ARCHWAY_ADMIN_TOKEN`.

4. **Announce.** Share the release link and the install command:
   ```sh
   ARCHWAY_REPO=hacrex/Archway-Router sh scripts/install.sh --service
   ```

## What users need to do themselves

- Set `ARCHWAY_REPO` before running `archway update`.
- Set `ARCHWAY_ADMIN_TOKEN` (16+ chars) to enable the admin UI.
- Set `ARCHWAY_MASTER_KEY` (from `archway keygen`) to save provider keys from the UI.
- Set provider keys (`GROQ_API_KEY_1`, `DEEPSEEK_API_KEY`, etc.) in the environment.
- Windows/macOS binaries are unsigned — SmartScreen/Gatekeeper will warn. See
  `SECURITY.md` for code-signing options.

## Known limitations (be honest with users)

- Breaker/cooldown/lockout state is in memory and resets on restart. SQLite
  storage is deferred until a build with Go module proxy access.
- Windows/macOS binaries are unsigned.
- No real-world validation with production provider keys yet.
