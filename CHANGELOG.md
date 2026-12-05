# Changelog

All notable changes to this package. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow the package standards'
versioning rules: while the version is `0.x`, a minor release may break, a patch never does.

## [Unreleased]

### Added

- The coverage matrix of propaganistas/laravel-disposable-email 3.0.1, with the ability ids the Rust port owns.
- The bundled disposable domain list (`data/domains.json`), byte-identical to the PHP package's file, with the script that regenerates it (`scripts/update-domains.sh`).
- `disposable.Parse`, which decodes a domain list and refuses anything but a JSON array of non-empty strings.
