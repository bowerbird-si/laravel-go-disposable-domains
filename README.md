# laravel-go-disposable-domains

<!-- kit:badges -->
[![CI](https://img.shields.io/github/actions/workflow/status/bowerbird-si/laravel-go-disposable-domains/ci.yml?branch=main&style=flat&logo=githubactions&logoColor=white&label=CI)](https://github.com/bowerbird-si/laravel-go-disposable-domains/actions/workflows/ci.yml) [![status: alpha](https://img.shields.io/badge/status-alpha-orange?style=flat)](#status-and-licence) [![Go reference](https://img.shields.io/badge/pkg.go.dev-reference-blue?style=flat&logo=go)](https://pkg.go.dev/github.com/bowerbird-si/laravel-go-disposable-domains) [![docs](https://img.shields.io/badge/docs-guide-blue?style=flat&logo=readthedocs)](https://oss.bowerbird.si/go-disposable-domains/) [![PHP parity: full](https://img.shields.io/badge/parity-full%20%C2%B7%20105%20fixtures-brightgreen?style=flat&logo=php)](#php-parity) [![Go 1.27](https://img.shields.io/badge/Go-1.27-blue?style=flat&logo=go)](#compatibility) [![Licence: MIT](https://img.shields.io/badge/licence-MIT-blue?style=flat)](LICENSE)
<!-- /kit:badges -->

Go port of [`propaganistas/laravel-disposable-email`](https://github.com/Propaganistas/Laravel-Disposable-Email): a validation rule for Laravel for Go that rejects email
addresses on disposable domains. It follows the PHP package's 3.0.1 release. The domain list ships with
the module: 109,388 entries, byte for byte the file the PHP package ships. The `disposable:update`
command refreshes it from the sources you configure. A whitelist, subdomain matching and MX inspection
are there as in PHP. The checks also work without Laravel, from the framework-free `disposable` package.

**Status:** alpha. The first release is v0.1.0.

## Quick start

```sh
go get github.com/bowerbird-si/laravel-go-disposable-domains
```

Install the package and put the `Indisposable` rule on the email field:

```go
package main

import (
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"github.com/bowerbird-si/laravel-go-disposable-domains/laraveldisposable"
)

// SignupForm rejects disposable addresses, like PHP's ['required', new Indisposable].
type SignupForm struct {
	Email string `json:"email"`
}

// Rules checks the address. The Indisposable rule applies the email rule first.
func (f *SignupForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Email, rule.Required, laraveldisposable.Indisposable{}))
}

func main() {
	laravel.Run(laravel.Options{
		Packages: []laravel.Package{laraveldisposable.New()},
		Routes: laravel.Routes{Bare: func(route *routing.Router, _ *config.Config) {
			route.Post("/signup", func(r *web.Request) *web.Response {
				form, err := r.Validate[SignupForm]()
				if err != nil {
					return web.Fail(err)
				}
				return web.Text("welcome " + form.Email)
			})
		}},
	})
}
```

The same form and rule run in CI as `Example` in
[`laraveldisposable/example_test.go`](laraveldisposable/example_test.go). Posting to `/signup` gives:

| `email` | Status | Why |
| --- | --- | --- |
| `ada@example.com` | 200 | Not on the list. |
| An address on `yopmail.com` | 422 | "The email field must not be a disposable email address." |
| `"a@b"@yopmail.com` | 422 | The same message: the domain is the text after the last `@`. |
| `not-an-email` | 422 | The email rule's message: the rule checks the address first. |

The rule is not implicit: a missing or blank value passes unless `rule.Required` is there too.

## PHP parity

<!-- kit:parity -->
Follows [propaganistas/laravel-disposable-email](https://github.com/Propaganistas/Laravel-Disposable-Email) 3.0.1 (commit `c122db2140a3`).

| Parity level | Abilities | Covered | Diverged | Planned | PHP fixtures | Last verified |
| --- | --- | --- | --- | --- | --- | --- |
| full | 53 | 40 | 13 | 0 | 105 | 2026-12-05 |

Every ability is listed in [`parity.toml`](https://github.com/bowerbird-si/laravel-go-disposable-domains/blob/main/parity.toml), with the tests that cover it or the reason it differs.
<!-- /kit:parity -->

## Differences from PHP

The port keeps PHP's rule, list, command and service, and changes these on purpose. Each one is tested.

PHP is the oracle. The Rust port of the same PHP package runs the PHP package in a pinned image and
publishes the fixtures, which this repository copies with `scripts/kit parity sync`. Every fixture case
runs through this port: 63 of the 105 cases give PHP's answer, and the other 42 are the differences
below. Each of those is recorded with the port's result and its reason in
[`laraveldisposable/testdata/differences.json`](laraveldisposable/testdata/differences.json); PHP's result
is in the fixture of the case. The test fails when the port's answer drifts from what is recorded.

Two kinds of recorded case are not an observed difference in behaviour, and their reason says so.
A **structural comparison** reports the Go shape of something PHP has in another form, such as a fetcher
class name, a container alias or a string rule's parameters. An **adapted comparison** runs the nearest Go
configuration for a PHP one that Go cannot express, such as a non-array `sources` value. The fixtures
record PHP's lists without their array keys, so one difference is not visible in them: `Domains` returns a
dense slice, where PHP's `getDomains()` keeps the gaps left by the whitelist.

**Configuration and API**

- **No legacy `source` key.** `DISPOSABLE_SOURCES` lists every source; PHP's single-source fallback has no
  equivalent.
- **Settings are fixed at construction.** The service is immutable and safe for concurrent use, so PHP's
  setters (`setWhitelist`, `setIncludeSubdomains`, `setStoragePath`, `setCacheKey`, `setMxResolver`) become
  options: `disposable.WithWhitelist`, `WithIncludeSubdomains`, `WithStoragePath`, `WithCacheKey` and
  `WithMXResolver`, or the matching `Config` fields and `DISPOSABLE_*` variables.
- **MX answers are not memoised.** A Go service lives for the whole process, so PHP's per-object memo would
  grow with every submitted domain and keep stale answers.
- **The cached list expires, and an empty list is not cached.** The Laravel for Go cache has no entry without
  an expiry, so a saved list lives 30 days (`disposable.DefaultCacheTTL`) instead of until the next update.
  With a cache configured, `SaveToCache` refuses an empty list or an empty entry with an error and leaves
  the cached list as it was. Without a cache it does nothing, as PHP did for an omitted, null or empty
  list. `Domains` returns a dense slice; PHP's `getDomains()` kept the gaps that removing whitelisted
  entries left.
- **No string rule.** Laravel for Go has no string rule names to extend or give parameters to.
  `laraveldisposable.Indisposable{}.InspectMXRecords()` replaces `indisposable:mx` and
  `(new Indisposable)->inspectMxRecords()`. The rule's options return a copy; the value they are called
  on does not change.
- **The rule carries its message.** PHP reported the translation key `validation.indisposable` and left the
  text to the application. The rule uses `laraveldisposable.DefaultMessage` ("The :attribute field must not be
  a disposable email address."); `.Message(text)` replaces it.
- **No auto-discovery and no config file to publish.** The application lists the package in
  `laravel.Options.Packages` and configures it with environment variables or `New`'s configure functions.

**Matching**

- **The domain is the text after the last `@`, in its ASCII form.** It is lower-cased, converted to punycode,
  with full-width letters and the ideographic full stop mapped and one trailing root dot removed, by the same
  IDNA profile as the framework's email rule. PHP took the text after the first `@` and only lower-cased it,
  so `"a@b"@yopmail.com`, `user@ＹＯＰＭＡＩＬ.com`, `user@yopmail。com` and the Unicode spelling of a listed
  punycode domain all passed both PHP rule forms. When IDNA rejects a domain or an entry, the port compares
  lower-case text, as PHP did. A valid name has one identity, its ASCII form, and a rejected name has a key
  of its own, so no listed or whitelisted domain reaches another one, in whichever spelling it is given.
  A rejected name whose key, with its prefix, would be over 253 bytes has no key and matches nothing, where
  PHP's text comparison still found a listed parent in it. No domain name is that long.
- **`"0"` is an ordinary domain, and comparison is string equality.** PHP returned false for `"0"`, and its
  loose `in_array` matched `x@1e3` with a listed `1000`.
- **List and whitelist entries match case-insensitively and in any spelling.** PHP compared entries as
  written. A whitelist entry is taken off the list, and nothing more: with subdomain matching on, a listed
  domain above it still rejects the address, as in PHP.
- **MX inspection is bounded.** The lookup asks for the absolute ASCII name of the domain, with a context
  that ends after 5 seconds (`DISPOSABLE_MX_TIMEOUT`); at most 64 run at a time per service, and a listed
  domain is decided without a lookup. A domain that is not a valid name is not looked up. A lookup that
  yields no usable records gives no MX verdict; the domain is still checked by its own name.
  Records a resolver returns together with an error are used. The timeout is the deadline handed to the
  resolver: the default resolver honours it, and a custom resolver that ignores its context is not stopped.
  As in PHP, an MX host equal to the email domain counts only when subdomain matching is on, and MX hosts
  are checked even when the email domain is whitelisted.

**Storage, cache and updates**

- **A broken storage file falls back to the bundled list.** A file that is corrupt, empty or over 8 MiB is
  ignored, and the error is reported once per run of the same message. PHP threw a `TypeError` on every
  request for a corrupt file, and loaded `[]` for an empty one, so every address passed.
- **`disposable:update` refuses a bad list and writes nothing.** No sources, an empty result, a non-string or
  empty entry, or a list over 8 MiB (`disposable.MaxListBytes`) is an error. PHP wrote `[]` and exited 0 for
  an empty `sources` list, and stored `[null,"x.example"]` as it came.
- **Sources are http and https URLs and regular local files** (`disposable.DefaultFetcher`). An HTTP request
  has a 30-second timeout and every source an 8 MiB cap. On Unix a local file is opened with `O_NONBLOCK`,
  so a FIFO never waits for a writer, and it must be a regular file; a local read has no deadline. PHP
  accepted any PHP stream wrapper. The client sends no `Referer`, so a redirect to another origin does not
  carry the source's path or query; a client given with `WithHTTPClient` keeps its own redirect policy. A
  failing source is named by its position in the
  error, by category only: no error repeats a source, which can carry credentials or a token in its query.
  That holds for a custom `Fetcher` too: its error is replaced by its category, and its cause is kept out
  of the error. `errors.Is` still tells a timeout, a cancellation, a missing file and a permission denial
  apart.
- **The storage write replaces the file by rename**, after a temporary file in the same directory and an
  fsync of it; the directory's own sync is a best effort. A missing parent directory is created; PHP could
  not write the file then. After `SaveToStorage` and `Update` the saved list is in use at once; PHP waited
  for `bootstrap()`. `FlushStorage` makes the next check reload, which reads the cache
  first as ever: `FlushCache` removes a list kept there.
- **Loads never refill the cache.** Only `SaveToStorage`, `Update` and `SaveToCache` write it, so a process
  reading an old storage file cannot replace a newer list for every process; PHP's `bootstrap()` refilled it.
  When the cache refuses a new list, the process that saved it keeps the list and skips the cache until one
  of its own writes reaches it again, or it is built again. An update by another process does not change
  that. The whitelist applies to a list from the cache too, which PHP skipped. A cached value that is not a
  valid list is removed, as in PHP.
- **Over a shared cache, `disposable:update` holds a lock on that cache store while it runs.** The lock
  lasts ten minutes and is renewed while the update runs. It is a cooperation between updates, not a fence:
  it stops a second update that starts while one is running, and an update that finds the lock lost
  before it saves, which saves nothing, or lost or not to be checked after it saved: that update removes
  the cached list and loads the storage file again, so every process reads the latest save. It cannot
  order two updates that both reached their save, so where the order of the lists matters, one scheduler
  runs the update. A process that dies leaves the lock to expire. On the discard store the update runs
  without a lock. A failover store is refused: it cannot hold the list.
- **The list is held in memory.** It reloads at most once a minute (`DISPOSABLE_REFRESH_INTERVAL`), after a
  write, or on `Bootstrap`.
- **Long input is not read.** An address over `disposable.MaxEmailBytes` (4096 bytes) fails the rule as an
  invalid address before the email rule reads it; `IsDisposable` answers false without reading it, and
  `IsNotDisposable` and `IsIndisposable` answer true. A key over `disposable.MaxEntryBytes` (253 bytes)
  takes no part in matching; its entry stays in the list as stored. PHP had no bounds.

[Migrating from PHP](docs/migrating-from-php.md) has the Go equivalent of each PHP call.

## Installation and configuration

```sh
go get github.com/bowerbird-si/laravel-go-disposable-domains
```

Add `laraveldisposable.New()` to `laravel.Options.Packages`. Settings come from environment variables, or
from the configure functions of `laraveldisposable.New`:

```go
laraveldisposable.New(func(cfg *laraveldisposable.Config) {
	cfg.Whitelist = []string{"example.org"}
	cfg.IncludeSubdomains = true
})
```

| Variable | Default | Meaning |
| --- | --- | --- |
| `DISPOSABLE_SOURCES` | `https://cdn.jsdelivr.net/gh/disposable/disposable-email-domains@master/domains.json` | Comma-separated sources for `disposable:update`: http and https URLs, or local paths. Unset, blank, `null` and `empty` all select the default. |
| `DISPOSABLE_STORAGE` | `storage/framework/disposable_domains.json` | The file `disposable:update` writes. A relative path is relative to the application's base path. |
| `DISPOSABLE_WHITELIST` | empty | Comma-separated domains that are taken off the list. With subdomain matching on, a listed domain above one still rejects the address. |
| `DISPOSABLE_INCLUDE_SUBDOMAINS` | `false` | A subdomain of a listed domain is disposable too. |
| `DISPOSABLE_CACHE_ENABLED` | `true` | Keep the list in the application's cache, shared between processes. |
| `DISPOSABLE_CACHE_STORE` | the application's default store | Another cache store, by name. |
| `DISPOSABLE_CACHE_KEY` | `disposable_email:domains` | The cache key. `disposable-domains:update` is reserved for the update lock. |
| `DISPOSABLE_CACHE_TTL` | `720h` | How long the cache keeps the list. |
| `DISPOSABLE_REFRESH_INTERVAL` | `1m` | How often a check reloads the list; `0` loads it once. |
| `DISPOSABLE_MX_TIMEOUT` | `5s` | The bound of one MX lookup. |

An invalid value stops the application at start. A cache store that does not exist, or is a failover store,
is found when it is first used: a check then reports it and reads the storage file, and the update exits 1.

Run `disposable:update` to replace the bundled list with the current one from the sources. It prints
"Fetching from source...", "Saving response to storage..." and "Disposable domains list updated
successfully.", and exits 0. Any failure exits 1 without the last line. A fetch or validation failure leaves
the stored list as it was. A cache that cannot take the list does not undo the save, and the output says so.
Over a shared cache, a second update that starts while one is running exits 1 with "Another
disposable:update is already running." Run the update from one scheduler where the order of the lists matters.

Scheduling the update is the application's choice, in `laravel.Options.Schedule`:

```go
Schedule: func(ctx context.Context, s *schedule.Schedule) {
	s.Command("disposable:update").Daily()
},
```

The framework-free package needs none of this: `disposable.New()` checks against the bundled list. The
[guide](docs/index.md) covers the rule's options, checks from code, the whitelist, subdomain matching, MX
inspection and the framework-free package.

## Compatibility

<!-- kit:compatibility -->
| Module | Framework | Lowest supported | Latest tested | Go |
| --- | --- | --- | --- | --- |
| `github.com/bowerbird-si/laravel-go-disposable-domains` | `go.laravel.com` v0.2.0 | v0.2.0 | v0.2.0 | 1.27 |
<!-- /kit:compatibility -->

<!-- kit:counts -->
115 tests · 105 PHP fixtures · 6 fuzz targets (counted by `kit readme`)
<!-- /kit:counts -->

<!-- kit:related -->
## Related packages

- [`laravel-rust-disposable-domains`](https://github.com/bowerbird-si/laravel-rust-disposable-domains): the Rust version of this package.
<!-- /kit:related -->

## Contributing

Issues and pull requests are welcome, of any size: bug reports, failing test cases, docs fixes, new
features. Contributions written with AI coding agents are welcome too; please say what you checked. Run
`scripts/kit ci` before opening a pull request, and see [CONTRIBUTING.md](CONTRIBUTING.md). If you aren't
sure, open an issue first.

## Credits

Based on [propaganistas/laravel-disposable-email](https://github.com/Propaganistas/Laravel-Disposable-Email),
MIT. The domain list comes from
[disposable/disposable-email-domains](https://github.com/disposable/disposable-email-domains), MIT: the
bundled copy is the `domains.json` the PHP package ships at 3.0.1, and the default update source is that
project's published list. The licence notices are in [NOTICE](NOTICE).

## Status and licence

Maintenance status: active. Alpha, since v0.1.0. MIT licensed, see [LICENSE](LICENSE). Copyright (c) 2026
Bowerbird SI.

Community package, not affiliated with Laravel.
