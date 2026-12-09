# Contributing to laravel-go-disposable-domains

Thank you for helping. Every kind of contribution is welcome: bug reports, reproductions, failing tests,
parity cases, docs and typo fixes, and new features. Small pull requests are fine.

The general guide is the kit's
[CONTRIBUTING.md](https://github.com/bowerbird-si/package-kit/blob/0c7ac58ff1b0d84bc959cb2aa0582be9f1a5c261/CONTRIBUTING.md), and the rules
are the [package standards](https://github.com/bowerbird-si/package-kit/blob/0c7ac58ff1b0d84bc959cb2aa0582be9f1a5c261/STANDARDS.md). This
page adds what is specific to this package.

## AI-assisted contributions

Pull requests written with AI coding agents are welcome, on the same bar as any other: a behaviour change
includes a test, `scripts/kit ci` passes before merge, and the pull request says what you checked and what
happened. A failing test on its own is welcome too.

## Run the checks

```sh
scripts/kit ci          # everything CI runs
scripts/kit ci --list   # the steps; run one with scripts/kit ci <step>
```

You need git, Python 3.11 or newer and Go 1.27 or newer.

## Change behaviour

This package follows propaganistas/laravel-disposable-email, and PHP is the oracle:

1. Ask the fixture owner for a case that shows PHP's behaviour: open an issue or a pull request in the
   Rust port, [`bowerbird-si/laravel-rust-disposable-domains`](https://github.com/bowerbird-si/laravel-rust-disposable-domains).
   It runs the PHP package in a pinned image and publishes the fixtures; this repository copies them.
2. Run `scripts/kit parity sync` to copy the fixtures at the owner's new commit; it also updates
   `parity.toml`. CI checks that the copy equals the owner's files.
3. Make the Go change and its tests; mark the ability in `parity.toml`. `TestConformance` in
   `laraveldisposable/conformance_test.go` runs every case. A case this port answers on purpose
   differently goes into `laraveldisposable/testdata/differences.json` with its reason; running the
   test with `CONFORMANCE_RECORD=1` rewrites that file.

Never edit the copied fixtures by hand.

## Commits and pull requests

Conventional Commits (`fix: …`, `feat(config): …`, `feat!: …` for a breaking change). Describe what you
changed and how you tested it. A breaking change also adds a **Breaking:** line to `CHANGELOG.md`.

If your first CI run is waiting for approval, a maintainer will review it; you don't need to resubmit. A
maintainer reviews every pull request. If you aren't sure where to start, open an issue first.
