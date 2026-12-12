# Migrating from PHP

Each propaganistas/laravel-disposable-email call and its Go equivalent, followed by every place where the Go
port behaves differently.

In the tables, `domains` is the service: `laraveldisposable.From(ctx)` in an application, or the value
`disposable.New` returns. `disposable` is the module root package.

## Installation and configuration

| PHP | Go |
| --- | --- |
| `composer require propaganistas/laravel-disposable-email` | `go get github.com/bowerbird-si/laravel-go-disposable-domains@v0.2.0` |
| Provider auto-discovery | `Packages: []laravel.Package{laraveldisposable.New()}` in `laravel.Options` |
| `php artisan vendor:publish --tag=laravel-disposable-email` | Nothing to publish: environment variables, or `laraveldisposable.New(func(cfg *laraveldisposable.Config) { … })` |
| `config('disposable-email.sources')` | `DISPOSABLE_SOURCES`, or `cfg.Sources` |
| `config('disposable-email.source')` | No equivalent: list every source in `DISPOSABLE_SOURCES` |
| `config('disposable-email.fetcher')` | `cfg.Fetcher` |
| `config('disposable-email.storage')` | `DISPOSABLE_STORAGE`, or `cfg.StoragePath` |
| `config('disposable-email.whitelist')` | `DISPOSABLE_WHITELIST`, or `cfg.Whitelist` |
| `config('disposable-email.include_subdomains')` | `DISPOSABLE_INCLUDE_SUBDOMAINS`, or `cfg.IncludeSubdomains` |
| `config('disposable-email.cache.enabled')` | `DISPOSABLE_CACHE_ENABLED`, or `cfg.Cache` |
| `config('disposable-email.cache.store')` | `DISPOSABLE_CACHE_STORE`, or `cfg.CacheStore` |
| `config('disposable-email.cache.key')` | `DISPOSABLE_CACHE_KEY`, or `cfg.CacheKey` |

The Go package adds `DISPOSABLE_CACHE_TTL`, `DISPOSABLE_REFRESH_INTERVAL` and `DISPOSABLE_MX_TIMEOUT`; see
[Getting started](getting-started.md#settings).

## Validation

| PHP | Go |
| --- | --- |
| `'email' => 'indisposable'` | `rule.Field(&f.Email, laraveldisposable.Indisposable{})` |
| `'email' => 'indisposable:mx'` | `rule.Field(&f.Email, laraveldisposable.Indisposable{}.InspectMXRecords())` |
| `new Indisposable` | `laraveldisposable.Indisposable{}` |
| `(new Indisposable)->inspectMxRecords()` | `laraveldisposable.Indisposable{}.InspectMXRecords()`; it returns a copy of the rule |
| The `indisposable` key in `lang/en/validation.php` | `laraveldisposable.DefaultMessage`, replaced with `Indisposable{}.Message(text)` |

## The command

| PHP | Go |
| --- | --- |
| `php artisan disposable:update` | `go run . disposable:update` |
| `Schedule::command('disposable:update')->daily()` | `s.Command("disposable:update").Daily()` in `laravel.Options.Schedule` |

## The service

| PHP | Go |
| --- | --- |
| `app('disposable_email.domains')`, the `DisposableDomains` facade | `laraveldisposable.From(ctx)` |
| `DisposableDomains::isDisposable($email)` | `domains.IsDisposable(ctx, email)` |
| `DisposableDomains::isDisposable($email, checkMx: true)` | `domains.IsDisposable(ctx, email, disposable.CheckMX())` |
| `isNotDisposable($email)` | `domains.IsNotDisposable(ctx, email)` |
| `isIndisposable($email)` | `domains.IsIndisposable(ctx, email)` |
| `getDomains()` | `domains.Domains(ctx)`, a dense slice where PHP's array kept gaps after the whitelist was removed |
| `bootstrap()` | `domains.Bootstrap(ctx)`, which returns the errors met on the way |
| `saveToStorage($domains)` | `domains.SaveToStorage(ctx, list)` |
| `flushStorage()` | `domains.FlushStorage()` |
| `saveToCache($domains)` | `domains.SaveToCache(ctx, list)`; with a cache it refuses an empty list or entry, where PHP did nothing for an omitted, null or empty list |
| `flushCache()` | `domains.FlushCache(ctx)` |
| `getWhitelist()` / `setWhitelist($whitelist)` | `domains.Whitelist()` / `disposable.WithWhitelist(…)`, `cfg.Whitelist` |
| `getIncludeSubdomains()` / `setIncludeSubdomains($include)` | `domains.IncludeSubdomains()` / `disposable.WithIncludeSubdomains(…)`, `cfg.IncludeSubdomains` |
| `getStoragePath()` / `setStoragePath($path)` | `domains.StoragePath()` / `disposable.WithStoragePath(…)`, `cfg.StoragePath` |
| `getCacheKey()` / `setCacheKey($key)` | `domains.CacheKey()` / `disposable.WithCacheKey(…)`, `cfg.CacheKey` |
| `setMxResolver($resolver)` | `disposable.WithMXResolver(…)`, or `cfg.MXResolver`: a `disposable.MXResolver`, such as `disposable.MXResolverFunc` |
| `Contracts\Fetcher::handle($url): array` | `disposable.Fetcher`: `Fetch(ctx, source) ([]byte, error)` returns the raw bytes, and the package parses them |
| `Fetcher\DefaultFetcher` | `disposable.NewDefaultFetcher()` |
| The bundled `domains.json` | `disposable.Bundled()`, a copy of the same file |

## What behaves differently

These differences are deliberate. Each one is tested.

**Configuration and API**

- **No legacy `source` key.** `DISPOSABLE_SOURCES` lists every source.
- **Settings are fixed at construction.** The service is immutable and safe for concurrent use, so PHP's
  setters `setWhitelist`, `setIncludeSubdomains`, `setStoragePath`, `setCacheKey` and `setMxResolver` become
  the options `disposable.WithWhitelist`, `WithIncludeSubdomains`, `WithStoragePath`, `WithCacheKey` and
  `WithMXResolver`, or the matching `Config` fields and `DISPOSABLE_*` variables.
- **MX answers are not memoised.** A Go service lives for the whole process, so PHP's per-object memo would
  grow with every submitted domain and keep stale answers.
- **The cached list expires, and an empty list is not cached.** The Laravel for Go cache has no entry without
  an expiry, so a saved list lives 30 days (`disposable.DefaultCacheTTL`) instead of until the next update.
  With a cache configured, `SaveToCache` refuses an empty list or an empty entry with an error and leaves
  the cached list as it was. Without a cache it does nothing, as PHP did for an omitted, null or empty
  list. `Domains` returns a dense slice; PHP's `getDomains()` kept the gaps that removing whitelisted
  entries left.
- **No string rule and no rule parameters.** Laravel for Go has no string rule names to extend or give
  parameters to. `Indisposable{}.InspectMXRecords()` replaces `indisposable:mx` and
  `(new Indisposable)->inspectMxRecords()`. The rule's options return a copy; the value they are called
  on does not change.
- **The rule carries its message.** PHP reported the translation key `validation.indisposable` and left the
  text to the application. The rule uses `laraveldisposable.DefaultMessage`, "The :attribute field must not be
  a disposable email address."; `.Message(text)` replaces it.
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
  ignored, and the error is reported once per run of the same message. PHP threw a `TypeError` on every request for
  a corrupt file, and loaded `[]` for an empty one, so every address passed.
- **`disposable:update` refuses a bad list and writes nothing.** No sources, an empty result, a non-string or
  empty entry, or a list over 8 MiB (`disposable.MaxListBytes`) is an error. PHP wrote `[]` and exited 0 for
  an empty `sources` list, and stored `[null,"x.example"]` as it came.
- **Sources are http and https URLs and regular local files** (`disposable.DefaultFetcher`). An HTTP request
  has a 30-second timeout and every source an 8 MiB cap. On Unix a local file is opened with `O_NONBLOCK`,
  so a FIFO never waits for a writer, and it must be a regular file; a local read has no deadline. PHP
  accepted any PHP stream wrapper. The client sends no `Referer`, so a redirect to another origin does not
  carry the source's path or query; a client given with `WithHTTPClient` keeps its own redirect policy. An error names a failing source by its position and
  gives its category only: it never repeats the source. That holds for a custom `Fetcher` too, whose error
  is replaced by its category and whose cause is kept out of the error. `errors.Is` still tells a timeout, a
  cancellation, a missing file and a permission denial apart.
- **The storage write replaces the file by rename**, after a temporary file in the same directory and an
  fsync of it. Atomic replacement depends on the platform and filesystem. A missing parent directory is created. After `SaveToStorage` and `Update` the saved list is in use at once; PHP waited for
  `bootstrap()`. `FlushStorage` makes the next check reload, which reads the cache first as ever:
  `FlushCache` removes a list kept there.
- **Loads never refill the cache.** Only `SaveToStorage`, `Update` and `SaveToCache` write it, so a process
  reading an old storage file cannot replace a newer list for every process; PHP's `bootstrap()` refilled it.
  When the cache refuses a new list, the process that saved it keeps the list and skips the cache until one
  of its own writes reaches it again, or it is built again. An update by another process does not change
  that. The whitelist applies to a list from the cache too, which PHP skipped. A cached value that is not a
  valid list is removed, as in PHP.
- **Over a shared cache, `disposable:update` holds a lock on that cache store while it runs.** The lock
  lasts ten minutes and is renewed while the update runs. It is a cooperation between updates, not a fence:
  an update that finds it lost before it saves saves nothing, and one that finds it lost after it saved
  removes the cached list. It cannot order two updates that both reached their save, so where the order of
  the lists matters, one scheduler runs the update. On the discard store the update runs without a lock,
  and a failover store is refused.
- **Long input is not read.** An address over `disposable.MaxEmailBytes` (4096 bytes) fails the rule as an
  invalid address before the email rule reads it; `IsDisposable` answers false without reading it, and
  `IsNotDisposable` and `IsIndisposable` answer true. The framework reads the whole value before the rule,
  to tell whether it is blank. A key over `disposable.MaxEntryBytes` (253 bytes) takes no part in matching;
  its entry stays in the list as stored.
- **The list is held in memory.** It reloads at most once a minute (`DISPOSABLE_REFRESH_INTERVAL`), after a
  write, or on `Bootstrap`.
