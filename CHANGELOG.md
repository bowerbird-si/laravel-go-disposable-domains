# Changelog

All notable changes to this package. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow the package standards'
versioning rules: while the version is `0.x`, a minor release may break, a patch never does.

## [Unreleased]

## [0.4.0] - 2026-12-28

Requires `go.laravel.com` v0.7.0 (was v0.4.0).

### Changed

- **Breaking:** requires `go.laravel.com` v0.7.0 (was v0.4.0).

### Migration from 0.3

Before, your application's `go.mod` listed:

```go
require (
    github.com/bowerbird-si/laravel-go-disposable-domains v0.3.0
    go.laravel.com v0.4.0
)
```

Update both dependencies:

```sh
go get go.laravel.com@v0.7.0 github.com/bowerbird-si/laravel-go-disposable-domains@v0.4.0
go mod tidy
```

After, your `go.mod` should list:

```go
require (
    github.com/bowerbird-si/laravel-go-disposable-domains v0.4.0
    go.laravel.com v0.7.0
)
```

No package API changes are needed.

## [0.3.0] - 2026-12-17

Requires `go.laravel.com` v0.4.0 (was v0.3.0).

### Changed

- **Breaking:** requires `go.laravel.com` v0.4.0 (was v0.3.0).

### Migration from 0.2

Before, your application's `go.mod` listed:

```go
require (
    github.com/bowerbird-si/laravel-go-disposable-domains v0.2.1
    go.laravel.com v0.3.0
)
```

Update both dependencies:

```sh
go get go.laravel.com@v0.4.0 github.com/bowerbird-si/laravel-go-disposable-domains@v0.3.0
go mod tidy
```

After, your `go.mod` should list:

```go
require (
    github.com/bowerbird-si/laravel-go-disposable-domains v0.3.0
    go.laravel.com v0.4.0
)
```

No package API changes are needed.

## [0.2.1] - 2026-12-12

### Changed

- Report observed, structural and adapted conformance comparisons separately.
- Extend regression coverage for cache trust, flush order, rule copies and lock release.
- Clarify when list updates reach other processes and how whitelist entries are matched.
- Upgrade the package kit to v0.3.20.

## [0.2.0] - 2026-12-11

Requires go.laravel.com v0.3.0 (was v0.2.0).

### Changed

- **Breaking:** requires `go.laravel.com` v0.3.0 (was v0.2.0).

### Migration from 0.1

Before, in your application's `go.mod`:

```text
require (
    github.com/bowerbird-si/laravel-go-disposable-domains v0.1.0
    go.laravel.com v0.2.0
)
```

Upgrade both requirements from your application directory:

```sh
go get github.com/bowerbird-si/laravel-go-disposable-domains@v0.2.0 go.laravel.com@v0.3.0
go mod tidy
```

No changes to this package's imports or calls are needed.

## [0.1.0] - 2026-12-08

### Added

- The coverage matrix of propaganistas/laravel-disposable-email 3.0.1, with the ability ids the Rust port owns.
- The bundled disposable domain list (`data/domains.json`), byte-identical to the PHP package's file, with the script that regenerates it (`scripts/update-domains.sh`).
- `disposable.Parse`, which decodes a domain list and refuses anything but a JSON array of non-empty strings.
- The framework-free `disposable` package: `New` with options for the whitelist, subdomain matching, the storage file, the cache, the sources, the fetcher and the MX resolver; the checks `IsDisposable`, `IsNotDisposable` and `IsIndisposable` with `CheckMX`; `Bootstrap`, `ReloadFromStorage`, `Domains`, `Fetch`, `Update`, `SaveToStorage`, `FlushStorage`, `SaveToCache` and `FlushCache`; `DefaultFetcher`.
- `WithErrorHandler`, which receives load errors that happen during a check, once per run of the same error.
- Fuzz targets for the list parser, the email domain split and normalisation, and the matching: `FuzzParse`, `FuzzEmailDomain`, `FuzzIsDisposable`.
- The threat model in `design/threat-model.md`.
- The Laravel for Go adapter `laraveldisposable`: the package (`New`, `Register`), settings from `DISPOSABLE_*` variables and `Config`, `From(ctx)` for the service, the `Indisposable` validation rule with `InspectMXRecords()` and `Message()`, and the `disposable:update` command.
- The conformance runner: every fixture case of the Rust port (105 cases from the pinned PHP image) runs through this port; 63 give PHP's answer and 42 deliberate differences are recorded with their reason in `laraveldisposable/testdata/differences.json`.
- Bounds and guards on untrusted input, from the release reviews: an address over `disposable.MaxEmailBytes` and a key over `disposable.MaxEntryBytes` take no part in a check, the bound being on the key after IDNA maps it; a name IDNA rejects has a key in a namespace of its own, so a whitelist entry in a rejected spelling cannot remove a valid entry, and it finds its listed parents by the spelling as written, for an MX host too, whatever the order of the records; a failing source is named by its position in errors that never repeat a source, for a custom fetcher too, whose error is replaced by its category and whose cause is kept out of the error, with every classification of a joined error kept; the default HTTP client sends no `Referer`, so a redirect does not carry a source's path or query to another origin; local files are opened without blocking on Unix and must be regular files; `FlushStorage`, a save and a cache-only save share the lock of the write path; a saved list stays in use after the cache refused it, until one of the process's own writes reaches the cache again; MX lookups ask for the absolute name; a nil fetcher or MX resolver is refused at construction; a list that is not UTF-8, that escapes an unpaired surrogate, or that has an entry which is empty, is refused, as PHP's `json_decode` refused the first two.
- `disposable:update` holds a lock on the cache store the list is published to, for ten minutes, renewed while it runs. It is a cooperation between updates, not a fence: an update that finds the lock lost before it saves saves nothing, and one that finds it lost, or no longer to be checked, after it saved removes the cached list and loads the storage file again without reading the cache. The discard store is told apart by its type, renewal stops before the lock is released, and the store's release gets a context that ends. No text of a cache store's error reaches the console: it can repeat the store's configuration or a lock's owner. On the discard store it runs without a lock. A failover store and the lock's name as cache key are refused. A release that fails after the save is reported, and the update's outcome stands.
- Fuzz targets `FuzzMXHostKeys`, `FuzzCacheBridge` and `FuzzIndisposableRule`.
