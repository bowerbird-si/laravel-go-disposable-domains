# Changelog

All notable changes to this package. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow the package standards'
versioning rules: while the version is `0.x`, a minor release may break, a patch never does.

## [Unreleased]

### Added

- The coverage matrix of propaganistas/laravel-disposable-email 3.0.1, with the ability ids the Rust port owns.
- The bundled disposable domain list (`data/domains.json`), byte-identical to the PHP package's file, with the script that regenerates it (`scripts/update-domains.sh`).
- `disposable.Parse`, which decodes a domain list and refuses anything but a JSON array of non-empty strings.
- The framework-free `disposable` package: `New` with options for the whitelist, subdomain matching, the storage file, the cache, the sources, the fetcher and the MX resolver; the checks `IsDisposable`, `IsNotDisposable` and `IsIndisposable` with `CheckMX`; `Bootstrap`, `Domains`, `Fetch`, `Update`, `SaveToStorage`, `FlushStorage`, `SaveToCache` and `FlushCache`; `DefaultFetcher`.
- `WithErrorHandler`, which receives load errors that happen during a check, once per distinct error.
- Fuzz targets for the list parser, the email domain split and normalisation, and the matching: `FuzzParse`, `FuzzEmailDomain`, `FuzzIsDisposable`.
- The threat model in `design/threat-model.md`.
- The Laravel for Go adapter `laraveldisposable`: the package (`New`, `Register`), settings from `DISPOSABLE_*` variables and `Config`, `From(ctx)` for the service, the `Indisposable` validation rule with `InspectMXRecords()` and `Message()`, and the `disposable:update` command.
- The conformance runner: every fixture case of the Rust port (105 cases from the pinned PHP image) runs through this port; 63 give PHP's answer and 42 deliberate differences are recorded with their reason in `laraveldisposable/testdata/differences.json`.
- Bounds on untrusted input, from the release reviews: an address over `disposable.MaxEmailBytes` and an entry over `disposable.MaxEntryBytes` take no part in a check; a failing source is named by its position in errors, which never repeat a URL; local files are opened without blocking and must be regular files; `FlushStorage` shares the lock of the write path; a saved list stays in use after the cache refused it; MX lookups ask for the absolute name; a typed nil dependency is refused at construction; `disposable:update` holds a lock over a shared cache.
- Fuzz targets `FuzzMXHostKeys` and `FuzzCacheBridge`.
