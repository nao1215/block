# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.8.1] - 2026-12-24

### Added

- The README and the install page show how to install block on Windows with Scoop, from the bucket at https://github.com/nao1215/scoop-bucket.

### Fixed

- An archive whose symlinks lead out of the install directory through one another is refused with the path-escape error, and so is a hard link that reaches a file that way. Each target was checked as text only, so a link to `up/..` passed even when `up` was itself a link.
- `block lock` no longer fails on an `http` source whose newest tag has no files on the download server yet. It takes the newest of the last three tags that has files, so `bitcoin-core = "32"` locks 32.1 while 32.2 is tagged but not uploaded. A version written in full is still tried as written.
- `agave` no longer claims macOS x86-64. Anza stopped publishing that prebuilt from v4.5.0, so on an Intel Mac block pointed at an archive that does not exist.

### Changed

- When block resolves a version constraint, a release that publishes no assets is passed over like a draft, and the newest older release that carries files is chosen instead. An upstream can publish a release before its build uploads anything (agave v4.5.0 was the latest release for days with no files), and block used to pick it and fail with BLK2004 for every platform. When no matching release has files, the refusal is BLK2002 and counts the releases that publish no assets. A version already pinned in the lockfile is not changed.
- CI installs the latest atago release instead of a pinned version; the suite passes on atago v0.33.0. The specs name fixture files with `path:` instead of the deprecated `file:`, and compare files byte for byte with `equals_bytes:` instead of `equals:`.

## [0.8.0] - 2026-11-19

### Fixed

- `agave` no longer claims Windows. Anza stopped publishing the Windows prebuilt from v4.4.0, so on Windows block resolved the newest release and pointed at an archive that does not exist. block now says that agave ships nothing for windows/amd64. The registry is synced to block-registry 1fc2a877bd2c.
- Pre-release ordering follows semver for two kinds of identifier it got wrong. An identifier with a hyphen such as `-1` (in `1.0.0-rc.-1`) was read as the number -1 and sorted before `rc.1`; it is alphanumeric and now sorts after every numeric identifier. A numeric identifier too long for an integer was compared as text, so `rc.100000000000000000000` sorted before `rc.99999999999999999999`; numbers now compare by value at any length.

### Removed

- The `github.com/nao1215/block/cmd` package moved to `internal/cmd`. It only held the command line's wiring (`Main`, `Execute`, `ExitError`, `Links`), and pkg.go.dev lists no importers (2026-11-19). The `block` command is unchanged.

### Changed

- Dependencies: golang.org/x/sync v0.25.0, spf13/pflag v1.1.0.
- CI runs the E2E suite with atago v0.26.3, the benchmarks with himorime v0.6.1 and govulncheck v1.10.0. The gitleaks workflow is renamed to `gitleaks.yml` and skips Dependabot's read-only runs. The README coverage badge now comes from octocovs-central-repo instead of an SVG committed to this repository, and the badges follow the order the other nao1215 tools use.
- CI scans the repository with gosec and Trivy on every pull request (Trivy covers dependency vulnerabilities, committed secrets and misconfigurations, and also runs daily). Workflow actions are recorded in `.github/workflows/actions.lock`, which CI verifies against the pinned commits.
- Tests check version parsing and ordering with property-based tests (pgregory.net/rapid) and compare `Compare` with golang.org/x/mod/semver, both test-only dependencies. The README gets a Testing section.
- Mutation testing with gremlins v0.6.0 runs weekly over every package and on each pull request over the changed lines. The first full run killed 811 of 903 mutants (89.81%).

## [0.7.4] - 2026-11-09

### Changed

- The prebuilt binaries are built with Go 1.27.3. The v0.7.3 binaries were built with Go 1.27.1, before the standard library fixes released with Go 1.27.2 and 1.27.3, such as GO-2026-6617 in `net/http` and GO-2026-6809 in `crypto/x509`.
- Release archives and Linux packages now include the license texts of the linked dependencies under THIRD_PARTY_LICENSES/. CI checks dependency licenses on Linux, Windows, and macOS.

## [0.7.3] - 2026-09-28

### Fixed

- A version constraint in `block.toml` that carries build metadata (`"1.8.0-rc1+build"`) or an empty pre-release (`"0.0.0-+"`) is now refused as a manifest error (`BLK1002`) that says what is wrong. It used to be accepted, name a pre-release no tag could have, and fail later as "no release satisfies the constraint". Build metadata does not select a release, so write the constraint without it. A version with a second `+` inside its build metadata (`1.0.0+b+c`) is refused as well.

### Changed

- Release artifacts now ship with SLSA build provenance as a release asset (`multiple.intoto.jsonl`), which `slsa-verifier verify-artifact` checks against a downloaded archive without the GitHub CLI. The release run verifies every published archive against it before finishing. The GitHub attestation checked by `gh attestation verify` is still published.

## [0.7.2] - 2026-09-21

### Changed

- Building from source now needs Go 1.26 or later (was 1.25). golang.org/x/sync v0.23.0, which this update takes, declares `go 1.26.0`, and Go 1.26 and 1.27 are the two releases the Go team still supports. Prebuilt binaries are unaffected.

## [0.7.1] - 2026-09-12

### Changed

- The E2E suite runs with atago v0.22.0. The 194 scenarios were run locally against it before the pin moved.

### Removed

- The Scoop bucket. `scoop bucket add nao1215 https://github.com/nao1215/block` no longer has anything to install. A bucket hosted in its own repository is not in Scoop's known-bucket list, so `scoop search block` never found it — reaching it meant reading this README, already using Scoop, and typing the repository URL. It also published by committing into `main`, which fails the day this repository gets branch protection, and fails after the GitHub Release exists but before build provenance is attested, which cannot be added to a tag afterwards. Windows users install with `go install` or the `zip` archive on the release page. Anyone who added the bucket can drop it with `scoop bucket rm nao1215`.

### Changed

- `github.com/spf13/pflag` updated to 1.0.10. The `go` directive stays at 1.25.0.
- The unit-test matrix ceiling tracks the newest Go release instead of `"1"`, which setup-go was still resolving to 1.26 after 1.27 shipped, and the artifact-producing, E2E, coverage and registry jobs build with the current stable toolchain rather than the go.mod floor.

## [0.7.0] - 2026-08-24

A release about `block sync` answering the question it was asked. The shim
directory is global — one file per command for every project on the machine —
and sync reported what it wrote into it, so a Foundry project that had
upgraded block was told it had synced tools it has never locked. It now
reports the project's own toolchain, and `--verbose` is where the
machine-wide view moved to. The cookbook gains the recipe for the other half
of pinning Foundry: the Solidity compiler Forge would otherwise fetch itself.

### Added
- `block sync --verbose` reports the shim directory, the files the run wrote
  into it and every command it holds. That is the machine-wide view, which is
  what the default report deliberately no longer prints.
- A cookbook recipe for pinning the Solidity compiler alongside Foundry.
  `forge` downloads a `solc` of its own through svm unless it is handed one,
  so `foundry = "1.7"` on its own leaves the compiler outside `block.lock`;
  the recipe pins both and builds with
  `block exec forge build --use "$(block which solc)" --offline`.

### Changed
- `block sync` reports the commands of the project in front of it rather than
  the shim files it wrote. The shim directory is global — it holds what every
  project on the machine ever synced, and every file in it is rewritten
  whenever the block binary it points at changes — so a Foundry project that
  had upgraded block was told it had synced `gaiad`, `hermes` and `besu`. The
  last line is now `commands: anvil, cast, chisel, forge`, taken from
  `block.lock`, and it is printed whether or not anything was installed, so a
  second sync says what the project provides too. Nothing is deleted, and how
  a shim resolves and runs a command is unchanged.

## [0.6.1] - 2026-08-24

A release about one refusal saying what it saw. `block lock` no longer
answers "no published release" without saying whether the tags it checked had
no release behind them, were drafts, or were pre-releases, and a release that
carries no assets at all says so instead of listing none.

### Changed
- BLK2002 says why each of the tags it checked was passed over — a tag
  pushed with no release behind it, a draft, or a pre-release — instead of
  only that no published release matched. A line that has only ever shipped
  pre-releases, such as `hyperledger-labs/yui-relayer`, now reads
  `checked the newest 10 matching tags: 10 are pre-releases`, and
  `block explain BLK2002` names the fix for each of the three.
- BLK2004 for a release that publishes no assets at all says so, rather than
  listing an empty set of assets as if the recipe had merely named the file
  wrong.

## [0.6.0] - 2026-08-23

A release about what happens before the first byte moves. A channel can be
pinned by the tag of one of its releases rather than only by the tag that
floats, `block lock` finds out that a tool has no build for a platform you
declared before it downloads anything for the tools that do, and a disk that
runs out mid-install now says so with a code instead of a bare syscall error.

### Added
- A channel can be asked for by the tag of one of its releases:
  `foundry = "nightly-e469863b1ac3f2d9d48f9d25d068a14861060cb3"`. It is the
  same channel with the floating taken out — the same recipe, the same
  channel assets, the same URL and SHA-256 in `block.lock` — resolved in one
  request and pinned to itself, so re-running `block lock` writes the same
  pin back. It exists because a moving tag is the upstream's to stop moving:
  Foundry still publishes a `nightly-<commit>` tag every night, but no longer
  retags `nightly` onto the newest of them, and `foundry = "nightly"` follows
  a tag that has stood still. Both forms keep working; a commit the upstream
  does not publish is BLK2003, and a release line the recipe does not declare
  is BLK2009.
- BLK4006 for a write with nowhere to go. Running out of disk space or
  exceeding a quota while unpacking an artifact or writing a download used to
  surface as whatever the operating system said, with no code to look up
  (`block: cosmos-relayer: extract …: write …: disk quota exceeded`). It is
  now told apart from the store being unwritable for other reasons (BLK4005)
  by the error number rather than by the wording, on Unix and on Windows, and
  `block explain BLK4006` says what to free.

### Changed
- `block lock` checks that every tool ships for every platform asked for
  before it fetches anything. Which platforms a recipe covers is static, so a
  toolchain whose last tool has no build for a declared platform used to
  download the artifacts of every tool before it and then write no lockfile.
  The refusal is the same BLK2007, with the same alternatives listed; only
  the downloads that preceded it are gone.
- The Security page now opens with what block installs and why: prebuilt
  artifacts an upstream published, never a source build, so no dependency
  resolver, build script or system toolchain is part of what runs while a
  tool is installed. It says what that does not buy as well — a digest pins
  the bytes, not the safety of what is in them or the identity of whoever
  published them.

## [0.5.0] - 2026-08-23

The release that fills in around `lock → sync → exec` without moving it: sync
installs a toolchain a few tools at a time instead of one after another,
`block which` says which executable exec runs, and the shell can complete
block's commands, the project's tools and the registry's ecosystems. With it,
the private-release and download-bound fixes that landed since 0.4.0.

### Fixed
- A private repository's release asset could be resolved with `GITHUB_TOKEN`
  but never installed: the token went to the API and not to the download,
  and the asset's browser URL answers a browser session alone. `block lock`
  now records the asset's API URL beside it — for a private repository only,
  so the lockfile of a public project is unchanged whether or not a token is
  in hand — and `block sync` downloads from there with the token. The token
  goes to the GitHub host it was given for (`BLOCK_GITHUB_API_URL`, or
  api.github.com) and to no other: a redirect to a release CDN drops it, and
  a pin whose API URL names some other host is refused rather than tried. A
  private pin synced without a token says so (BLK3001) instead of reporting
  the upstream's "not found".
- A download had no size limit: an upstream answering with an endless body
  filled the disk through the cache. A transfer now stops at 2 GiB — refused
  from the Content-Length before the body when the response says, and from
  the asset size the GitHub API reports before the pin is even written —
  and the partial file is discarded. BLK3004 names it.
- An archive's entry limit counted regular files only, so two hundred
  thousand directories, symlinks or hard links went through. Every member
  counts now, in tar and zip alike.
- A zip symlink whose target was longer than the 4096 bytes block reads was
  cut at the limit and a link made to whatever path the cut left. It is
  refused whole (BLK6004).
- `manifest.Find` walked past a `block.toml` it could not stat as a file — a
  directory by that name, a link to nothing, a directory it may not read —
  and ran the nested project against a parent's manifest. Only a directory
  with no `block.toml` at all is walked past now; anything else by that name
  stops the search with BLK1002.

### Added
- BLK3004, "an artifact is larger than block will download".
- End-to-end scenarios for each of the above: a private release installed
  with the token through a signed redirect that refuses the token, a private
  pin synced without one, a token not sent to a host it is not for, a public
  pin unchanged by a token, an oversized asset refused at lock and at sync,
  a tar and a zip with too many entries, a zip link target too long, and a
  nested `block.toml` that is a directory or a dangling link.
- `block which <command>`: prints the absolute path of the executable
  `block exec <command>` would run, resolved from `block.toml`, `block.lock`
  and the store — never from `PATH`, so a same-named binary elsewhere on the
  machine does not change the answer. It fails where exec would — a missing
  or stale lockfile, a tool locked but not yet installed (BLK4004, run
  `block sync`) — and, unlike exec, which falls through to `PATH`, it refuses
  a command no locked tool provides (BLK5001). One line on stdout, nothing
  downloaded, installed or resolved.
- `block completion bash|zsh|fish|powershell` prints a shell completion script. Beyond
  commands and flags, completion is dynamic: `block lock <TAB>` offers the
  tools of `block.toml`, `block which <TAB>` the commands of `block.lock`,
  `block list <TAB>` the ecosystems of the embedded registry and
  `block explain <TAB>` the error codes. Completing never resolves,
  downloads or installs.

### Changed
- `block sync` downloads and installs several tools at once rather than one
  after another, bounded by a small limit block manages internally — there
  is no flag, variable or setting for it. The report is still one line per
  tool in lockfile order, printed once every tool has finished; the first
  failure cancels the rest and is the error reported. Checksum
  verification, the content-addressed cache, the atomic install, the
  private-asset token handling and the size limit are unchanged.

## [0.4.0] - 2026-08-22

A hardening release: two rounds of bug hunting over the paths the previous
one did not reach — signals, channels with hyphens, an unwritable store, the
leftovers of a killed run — with the tests that would have caught each one.

### Fixed
- One signal to `block exec` reached the child twice. The child was bound to
  the context block cancels on SIGINT and SIGTERM while the same signal was
  also forwarded, so a Ctrl-C arrived as SIGINT from the forwarder and
  SIGTERM from the cancellation — and a node that shuts down on the first
  signal and force-quits on the second was force-quit by one keystroke. A
  child that then exited 0 was reported as `BLK5002: context canceled` with
  status 1. The signal block receives is now forwarded exactly once, and the
  child's own exit status is what block reports.
- A channel whose name carries a hyphen — `pre-release` — lost half of it
  when a pin was re-read: the commit was taken from the tag after its first
  hyphen, so `{commit}` in the channel's asset rendered as `release-` and
  adding a platform to the kept pin failed with BLK2004.
- A store block cannot write to said "permission denied" with no code and no
  path. It is now BLK4005, naming the cache directory.
- A project directory block.lock cannot be written to was reported as
  BLK1004 — the code for a malformed lockfile, whose advice is not to
  hand-edit it. BLK1011 now says the directory refused the write.
- `block list Ethereum` was refused as an unknown ecosystem. The name is
  matched without regard to case, as a diagnostic code and a shim's command
  name already were.

### Added
- `block sync` clears what an interrupted run left behind: a download killed
  mid-transfer (`cache/.download-*`) and an extraction killed mid-way
  (`tools/<name>/.<install>.tmp-*`) were never removed by anything. Entries
  older than a day are swept before installing, so a sync running beside
  another never touches its in-progress files.
- BLK1011, "block.lock could not be written".
- Tests from a mutation audit of status, channel resolution, the archive
  link checks, the lockfile comparison, the store's install verification,
  the transport policy and the shim marker: rows sorted across both files, a
  hint that names `lock` before `sync`, a channel whose commit has no
  release (BLK2010) or a draft one, a link to exactly the parent of the
  install, a NUL in a zip link, each half of the Windows path check on its
  own, a copied-in-place-of-link executable keeping its bit, a redirect loop
  given up on after ten hops, and a no-op sync leaving the shim marker
  untouched. Plus unit tests for `LookPath` on both platforms, the shim
  fallback's loop guards, every channel validation error, and a Windows
  scenario for a channel pin.
- shellcheck runs over the shell scripts in CI, with `make shellcheck` for
  the same locally.

## [0.3.0] - 2026-08-22

Two things a project can now ask for that it could not before — a nightly, and
a read-only look at where its toolchain stands — and the fixes found while
hardening the parts that were already there.

### Fixed
- `ethereal` and `heimdall` no longer claim macOS x86-64. Both upstreams
  publish one macOS build, name it amd64, and ship an arm64 executable, so
  an Intel Mac was installing something that could not start.
- A tool that stopped having a `[tools.<name>.source]` of its own — promoted
  to a registry recipe and deleted from `block.toml` — left a pin that
  `sync` went on installing. The lockfile records the fingerprint of the
  source a pin was resolved from, and only the other direction was compared,
  so a source that was removed was not a change. It is now.
- An archive whose members link to each other could not be installed at all.
  Every link was refused, and real distributions rely on them — Nethermind
  ships `Nethermind.Runner` pointing at the executable beside it, and a
  versioned shared library is almost always a name and a link. A link is now
  extracted when what it points at resolves inside the install directory,
  and refused when it does not: an absolute target, a Windows path, a
  climb out with `..`, or a hard link to a member the archive never wrote.
  Where the filesystem will not make the link — Windows, without the
  privilege block will not ask for — the target is copied instead.

### Added
- Channels: a tool can ask for a release line an upstream publishes under a
  tag that moves — `foundry = "nightly"` — and `block.lock` still records
  something that does not. lock dereferences the moving tag and pins the
  release published for the commit under it, whose tag never moves again,
  with its URL and SHA-256. An upstream that publishes no such release cannot
  be pinned, and block says so (BLK2010) rather than recording a URL whose
  contents change; a channel a source does not publish is refused by name
  (BLK2009). A recipe declares its channels, because a channel names its
  assets after itself rather than after a version.
- A pre-release can be pinned by naming it exactly: `reth = "1.9.0-rc1"`.
  Dotted prefixes still never select one, so `"1.9"` cannot land on an rc.
- `block status`: one line per tool saying what `block.toml` asks for, what
  `block.lock` pins, whether that version is installed for this machine, and
  what to do about the difference — `ok`, `missing`, `damaged` or `stale`. It
  reports and nothing else: no resolution, no network, no download, no
  install, no shims, no lockfile, so it answers the same way with the network
  unplugged. Exit 0 when every tool is ok, 2 when something needs doing, 1 on
  error. `--json` prints the same report as one object, every key always
  present, for CI and other tools.
- Four tools in the registry, 51 now: `grandine` (Rust Ethereum consensus
  client), `nethermind` (.NET Ethereum execution client), `ethereal`
  (command-line Ethereum client, from the author of `ethdo`) and `heimdall`
  (EVM bytecode toolkit). Every one of them publishes prebuilt binaries with
  a SHA-256 beside them, so locking downloads nothing and installing builds
  nothing.
- Tests for the guards a mutation audit found nothing was holding: a store
  path component carrying a NUL, a pin kept although the project-local
  recipe beside it changed, a release with two assets of one name, two
  executables whose command names differ only in case, a diagnostic code
  registered twice, and the depth guard that stops two shim directories on
  PATH from handing a command back and forth.

### Fixed
- Two `block sync` runs at once — two projects, or a person and a build
  script — failed each other. The shim directory is global, and whoever lost
  the race to create a file got "file exists", both wrote the marker through
  one shared temporary name so one renamed a path the other had already
  moved, and a rebuild emptied the directory first, so a command the other
  project had just put there disappeared. Each shim is now built at a unique
  path and renamed into place, which is atomic: both runs finish and no
  command is ever missing in between.
- A rebuild of the shim directory no longer deletes, or turns into a shim, a
  file block did not put there. The marker records which commands the
  directory serves (`block-shims 3`), so a rebuild recreates exactly those; a
  marker from an older block is still recovered by looking at the directory.
- `block lock` asked GitHub for a second page of tags it could not have.
  The matching-refs endpoint answers a repository with many tags by returning
  all of them at once whatever `per_page` says — nine thousand refs, nearly
  four megabytes, for one such repository — and block only learned that from
  a second identical request. A response longer than the page asked for now
  ends the walk, halving the API calls for every repository with more than a
  hundred tags.
- A response larger than the 8 MiB block reads was reported as an invalid
  response from the API. It now says it is block's own limit.

## [0.2.0] - 2026-08-22

A bug-fix release. Three of these change what block accepts or says, which is
why it is a minor rather than a patch: a lockfile carrying a version like
"1.7.4-" is now refused, a recipe whose `{target}` table is incomplete is now
refused, and a project whose `platforms` list excludes the machine running
`sync` gets a different diagnostic code.

### Fixed
- An upstream can publish two tags that are one version to semver — "1.2" and
  "1.2.0", or a release and the same release carrying build metadata. Which of
  them `block lock` pinned depended on the order GitHub answered in, so the
  same manifest against the same upstream could produce two different
  lockfiles. Ordering is now total, and the plain spelling is the one pinned.
- `block explain +1005` and `-1005` printed a code; only the spellings block
  prints — `BLK1005`, `blk1005`, `1005` — are accepted now.
- An empty `argv[0]` made block run as a shim for a command called `.`: the
  guard against it never fired, because `filepath.Base("")` is `"."`. An
  invocation block cannot identify is block itself.
- `block sync` and `block exec` told a reader whose `block.toml` declares a
  `platforms` list that excludes their machine that `block.lock` was stale
  and to run `block lock` — a loop, since lock resolves exactly the platforms
  the manifest names and would write the same file back. They now report
  BLK1006 and name the edit that fixes it. Where re-running lock does help,
  the advice is unchanged.
- Every command run through `block exec` or a shim inherited a PATH ending in
  a separator when the environment's own PATH was empty. An empty PATH entry
  means the current directory to execvp, to the shell and to most tools, so
  the project's working directory was on the search path of every command the
  toolchain ran.
- `block lock` dropped the pin of a tool removed from `block.toml` without
  saying so; only `--check` named it. Both now print the dropped pin, in the
  same aligned column as the tools that were kept.
- A recipe whose artifact template uses `{target}` is now refused unless
  `[source.target]` names every platform it claims to ship for. One that did
  not resolved to "unsupported platform linux/arm64 (available: …,
  linux/arm64, …)", an error contradicting itself.
- Archive extraction is bounded as a whole (8 GiB, 200000 entries) and not
  only per file, which is what the per-file cap alone could not do: many
  small members fill a disk as well as one enormous one.
- A version ending in a bare hyphen (`1.7.4-`) parsed as the release before
  it while keeping the hyphen in its spelling, so a hand-edited `block.lock`
  could pin it and install into a `1.7.4--…` directory. It is now refused
  as an empty pre-release, the way an empty build field already was.
- After a block upgrade, rebuilding the global shim directory recreated only
  the commands of the project that noticed the upgrade; every other
  project's shims disappeared until that project synced again. The rebuild
  now recreates every command the directory already served.
- A download whose digest did not match the lockfile removed the blob it
  hashed to from the cache even when that blob was already there, verified,
  as another tool's artifact. Only a freshly written blob is discarded.
- A GitHub asset digest that is not 64 hex characters is no longer copied
  into `block.lock` — which would then have refused to read it — but
  treated as absent, so the artifact is downloaded and hashed instead.
- An archive member whose name carries a NUL byte is refused by name, with
  the member named in the error, instead of failing with the operating
  system's "invalid argument".
- A repository in a project-local source is checked for the characters
  GitHub allows in an owner or a name, so a typo is reported at the manifest
  instead of surfacing as a "not found" from the wrong API endpoint.

### Added
- Fuzz tests for the version constraint parser, the lockfile parse/marshal
  round trip, the manifest parser, archive member path resolution and
  lockfile `bin` entries. Their seed corpora run as ordinary unit tests.

### Changed
- The README, the documentation front page, the site tagline and the
  repository description say the same thing about what block is: a
  reproducible toolchain manager for blockchain development. Nothing about
  what block does changed.

## [0.1.0] - 2026-08-22

The first release. Everything below is new, so this entry describes what block
is rather than what changed.

### Added
- Three lifecycle commands: `block lock [tool...]` (resolve; `--check` reports
  without writing and exits 2 when the lock would change), `block sync`
  (install, never resolves or writes the lock) and `block exec <command>` (run,
  never installs). Beside them, three that only read: `block list [ecosystem]`
  (the embedded registry snapshot — offline, no `block.toml`, no token),
  `block explain <code>` (what a `BLK` diagnostic code means) and
  `block version` (also `block --version`, which prints the same two lines from
  the same code).
- `block.toml` manifest with dotted-prefix version constraints (`"1"`, `"1.7"`,
  `"1.7.4"`), an optional `platforms` list and project-local
  `[tools.<name>.source]` definitions.
- `block.lock` lockfile recording the exact version, executables, a
  fingerprint of a project-local recipe, and the download URL plus SHA-256 of
  every artifact per platform. The same manifest resolved against the same
  upstream produces the same bytes, whatever order the tools are written in.
- `block lock --check` compares the whole prospective lockfile, not just
  versions: a changed constraint, executables, unpack depth, project-local
  source or artifact URL is reported by name even when the resolved version
  is identical. It writes nothing and downloads nothing, and exits 2 when
  block.lock would change.
- `block lock` re-evaluates artifacts against the current registry recipe, so
  a recipe fix reaches the lockfile at an unchanged upstream version, while
  `block sync` keeps installing from the URLs and digests already locked. A
  recorded digest is reused whenever the URL is unchanged.
- `block exec` verifies offline that `block.lock` still matches `block.toml`
  and that the install is intact before running anything, and forwards
  `SIGINT` and `SIGTERM` to the child, reporting the child's exit status
  (`128+signal` when a signal ended it).
- A built-in registry of 47 recipes across 17 blockchain systems — Bitcoin,
  Ethereum, Solana, Cosmos and IBC, Celestia, Cardano, Aptos, NEAR, Starknet,
  Stellar, Avalanche, the Internet Computer, IPFS, Hyperledger Fabric, ZKsync
  and zero-knowledge circuits — all served by the two implemented source types.
  `block list` prints what the binary actually carries, and
  [doc/tools.md](./doc/tools.md), generated from the recipes, is the same
  catalogue as a page; neither this file nor the README keeps a second copy
  that could fall behind. The recipes are a vendored snapshot of
  [block-registry](https://github.com/nao1215/block-registry), and
  `block version` says which revision a binary carries.
- `block list` says what each tool is and which blockchain systems it serves;
  `block list <ecosystem>` narrows to one system and shows the commands each
  tool provides. A tool may serve several systems and is listed under each;
  an unknown name reports the ones that exist. Every recipe carries a
  required `ecosystems` list and a one-sentence `description`, both validated
  by the registry tests. The metadata is discovery only: block never derives
  a toolchain from an ecosystem.
- Source types: `github_release` (versions from git tags, artifacts from
  release assets — `.tar.gz`, `.tar.bz2` or `.zip` archives, or a single raw
  executable — using GitHub's per-asset sha256 when recorded) and `http`
  (prebuilt artifacts on the upstream's own server). `{commit}` covers
  vendors that name builds by the tagged commit, `{target}` those whose
  platform strings are not a product of OS and architecture, and
  `strip_components` unwraps versioned archive directories. Versions may be
  two-component (`29.0`) with a bare pre-release suffix (`29.1rc1`), as
  Bitcoin Core tags them. Drafts, pre-releases and unparsable tags are
  skipped.
- Shims: `block sync` puts one file per command in `$BLOCK_HOME/shims`, so
  that adding that directory to `PATH` once makes `forge`, `cast`, `geth` and
  the rest run the version the working directory's project locked. Each shim
  is the block binary under another name and resolves the project per
  invocation, so there is nothing per-project to generate, no shell hook, and
  nothing written to startup files. A shim resolves, downloads and installs
  exactly as much as `block exec` does: nothing, and the two are asserted to
  answer identically — same version, same exit status, same refusal. Outside a
  project, or for a command a project does not lock, it runs the next command
  of that name on `PATH`.
- Windows is a supported platform: `windows/amd64` and `windows/arm64` join
  the platform model, block itself ships Windows builds, and the shims are
  placed with hard links or copies rather than symlinks so no Developer Mode
  or elevation is needed. `$BLOCK_HOME` defaults to `%LOCALAPPDATA%\block`
  there. Which tools are installable is still the upstream's decision, and the
  registry records it per tool — see the Platforms column in
  [doc/tools.md](./doc/tools.md). block reports a platform an upstream does
  not ship for rather than substituting something else.
- The registry records what an upstream actually publishes rather than what it
  names: `circom` and `ethdo` publish one macOS build each, called `amd64` and
  containing an arm64 binary, so they are offered to Apple Silicon and refused
  on Intel instead of installing something that will not start.
- Content-addressed download cache and per-version installs under
  `$BLOCK_HOME`, shared across projects.
- `BLK` diagnostic codes on every refusal, a `block explain <code>` lookup and
  a generated reference page (`doc/errors.md`, published at
  https://nao1215.github.io/block/errors/). The thousands digit says where the
  fix lives — the project's own files, resolution, the download, the install,
  running a command, a refusal on security grounds. Every coded error exits 1;
  exit 2 stays what it was, `block lock --check` reporting that the lockfile
  would change.
- Security: HTTPS-only transport across redirects, streaming SHA-256
  verification, re-hashed cache hits, and defensive archive extraction — no
  traversal, no symbolic or hard links, no device nodes, no member naming a
  Windows drive or a UNC share, and no two members writing one file, all
  refused on every platform rather than only where the name would have meant
  something. Executable paths are validated identically in recipes and
  lockfiles, installs are atomic and marked complete only when every declared
  executable is present and runnable, the version alphabet is closed tightly
  enough that a hand-edited `block.lock` cannot name a path outside
  `$BLOCK_HOME`, a pinned version must satisfy the constraint it was resolved
  from, a release publishing one asset name twice is refused rather than
  resolved by picking one, and one command name may not mean two executables —
  across tools or within one, compared without regard to case everywhere. A
  recipe is data: there is no key that means "run this", in the registry or in
  a project's own source table.
- Offline atago end-to-end suite driving the real binary against a fake
  GitHub, plus unit tests for every pure package. The suite runs on Linux,
  macOS and Windows, and skips a scenario only where the thing it asserts does
  not exist on that platform.
- `make registry-live` and the scheduled *Registry (live)* workflow check
  every recipe against the real upstreams — newest stable version, artifact
  per platform, checksum, unpack, and a probe of every declared executable —
  on one runner per platform block supports, so routine upstream releases need
  no human attention.
- `make docs-smoke` and the scheduled *Documentation smoke* workflow read the
  quickstarts out of README.md and the website's front page and run them for
  real on a clean machine, so a promise that stops working fails in CI rather
  than in front of a reader.

[Unreleased]: https://github.com/nao1215/block/compare/v0.8.1...HEAD
[0.8.1]: https://github.com/nao1215/block/compare/v0.8.0...v0.8.1
[0.8.0]: https://github.com/nao1215/block/compare/v0.7.4...v0.8.0
[0.7.4]: https://github.com/nao1215/block/compare/v0.7.3...v0.7.4
[0.7.3]: https://github.com/nao1215/block/compare/v0.7.2...v0.7.3
[0.7.2]: https://github.com/nao1215/block/compare/v0.7.1...v0.7.2
[0.7.1]: https://github.com/nao1215/block/compare/v0.7.0...v0.7.1
[0.7.0]: https://github.com/nao1215/block/compare/v0.6.1...v0.7.0
[0.6.1]: https://github.com/nao1215/block/compare/v0.6.0...v0.6.1
[0.6.0]: https://github.com/nao1215/block/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/nao1215/block/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/nao1215/block/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/nao1215/block/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/nao1215/block/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/nao1215/block/releases/tag/v0.1.0
