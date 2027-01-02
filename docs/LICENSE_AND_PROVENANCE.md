# B06 — Source license, SBOM and release policy

## Current source and dependency inventory

- Archway repository source: MIT (root LICENSE, copyright notice retained).
- Go gateway module: github.com/example/archway, go 1.24. No project external Go
  modules, go.sum or bundled third-party AI runtime in the gateway release.
  The optional separate M1 desktop package has its own runtime lock and notice inventory. The admin HTML, JS, CSS remain embedded source.
- Go 1.26.12 runtime and standard library: BSD-3-Clause with Go patent notice.
  The toolchain separately bundles golang.org/x/crypto, x/net, x/sys and x/text
  under BSD-3-Clause; exact versions and actually imported packages vary by
  target and come from the toolchain. BoringSSL notices are included
  conservatively; releases build with CGO_ENABLED=0 and default GOEXPERIMENT.
- Container base: upstream distroless Debian image, separate OS/package license
  surface. BuildKit SBOM/provenance are requested; binary SBOM is not a full
  container OS inventory. Base digest is resolved and pinned for each release,
  not committed across releases; review image package licenses and CVEs before
  distribution.
- CI actions and govulncheck are build/verification tools, not Archway runtime
  dependencies. Workflow actions use full commit SHAs verified against the
  referenced upstream tags; scanner version is pinned to v1.1.4.
- No competitor source, model weights, logos or proprietary Atomic Chat UI
  assets are imported in these changes. Future desktop/MCP/RAG components
  require separate license and provenance review, including model weights
  and redistribution restrictions. This is not a legal opinion or an audit
  of every upstream dependency implementation.

## Automated gates

```sh
python3 scripts/release-evidence.py lint
sh scripts/build-release.sh dev
python3 scripts/release-evidence.py verify dist
```

Requirements: Go, Python 3, Git, zip, tar, sha256sum. Build uses local
toolchain, disables CGO and external Go module fetching, and rejects
unapproved dependencies. The reviewed policy in licenses/approved.json
hashes the root MIT notice and the Go distribution notices; license/version
changes require review, not automatic approval. All six target dependency
graphs are validated, including the Go distribution's vendored module names.

Each release contains six existing platform archive names, six matching
SPDX 2.3 JSON SBOM sidecars, two existing installer scripts and checksums.txt.
Each archive includes the executable, SPDX inventory, source revision and
build metadata, MIT license, Go and relevant vendor notices. Verify reopens
each archive, checks artifact/embedded executable SHA-256 digests, SPDX
sidecar equality, reviewed license hashes, source revision and target.
The SBOM is package-level, not an exhaustive file-level scan. Release builds
must be from clean Git checkouts. The dev build may identify a dirty checkout.

GitHub PR CI runs Go formatting/vet/race tests on Linux/Windows/macOS, binary
archive verification and a pinned govulncheck vulnerability scan. Tag
releases require the gate, verified archive content and GitHub OIDC build
provenance attestations before publishing; Docker BuildKit adds SBOM and
provenance for the multi-platform image and GitHub attests its digest.
GitHub artifact attestations replace the previous unverified Sigstore action
reference; these are not detached OS code signatures. A repository/plan that
cannot use attestations will fail the publication gate.

The release toolchain is pinned to the locally reviewed 1.26.12 to avoid
silent differences; the vulnerability gate intentionally fails on findings.
Go's security support is version-dependent: update to a supported, reviewed
toolchain and repeat the evidence and vulnerability checks before production
release. A successful license/hash check alone is not vulnerability clearance.

## Limitations and verification

Local tests verify the deterministic dependency gate, binaries, archive and
SBOM contents. The external vulnerability scan, GitHub attestation, Docker
build/push and remote CI require their actual hosted services; do not claim
they ran until results exist. No tags, artifacts or images are published by
this implementation. Installer/update clients keep their existing checksum
contract; checksum files downloaded from the same release are not independent
authenticity proof. For a real release additionally verify using GitHub CLI:

```sh
gh attestation verify archway_linux_amd64.tar.gz --repo hacrex/Archway-Router
```

No vendor-signed Windows/macOS code-signing certificates are configured.
No external competitor license clearance is granted by this gate.


## M1 desktop addition (separate preview artifacts)

The optional desktop shell uses official Electron 45.8.3 prebuilt archives.
The checksum lock records the six exact platform archive digests from the
official release SHASUMS256 file. Electron is MIT licensed and ships
Chromium/other component notices (LICENSES.chromium.html); the packaging
script retains these plus the Archway and reviewed Go toolchain notices.
No Electron source or binary is committed, and no npm dependency graph
is installed. The existing Go-only SBOM and release gate remain unchanged.
Review Electron/Chromium/Node vulnerability and support status, OS
dependencies and component-level redistribution terms before production
distribution. Preview build evidence is not complete desktop SBOM or
code signing. See docs/MILESTONE_1.md for package and signing limitations.
