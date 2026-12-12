# Getting started

Install the package, reject disposable addresses in a form, keep the domain list up to date, and use the
checks without Laravel.

## Install

```sh
go get github.com/bowerbird-si/laravel-go-disposable-domains@v0.2.0
```

The module needs Go 1.27. The Laravel adapter requires `go.laravel.com` v0.3.0.

The module has two packages:

- `laraveldisposable`: the Laravel for Go package, with the `Indisposable` rule and the `disposable:update`
  command.
- `disposable` (the module root): the checks and the list, with no framework.

## A signup form

Add the package to your application:

```go
laravel.Run(laravel.Options{
	Packages: []laravel.Package{laraveldisposable.New()},
	// ...
})
```

Put the `Indisposable` rule on the email field:

```go
type SignupForm struct {
	Email string `json:"email"`
}

func (f *SignupForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Email, rule.Required, laraveldisposable.Indisposable{}))
}
```

A route validates the form with `r.Validate[SignupForm]()`. With this form:

- An address on `example.com` passes.
- An address on `yopmail.com` fails with "The email field must not be a disposable email address."
- `"a@b"@yopmail.com` fails with the same message. The domain is the text after the last `@`.
- `not-an-email` fails with the email rule's message, "The email field must be a valid email address."

The rule applies Laravel's email rule first, so it needs no `rule.Email` beside it. It is not implicit: a
missing, null or blank value passes, as in PHP. Add `rule.Required` when the field is mandatory.

The [README's quick start](https://github.com/bowerbird-si/laravel-go-disposable-domains#quick-start) has the
whole program. It runs in CI as `Example` in `laraveldisposable/example_test.go`.

### The rule's options

`InspectMXRecords` also checks the mail servers of the address's domain (see
[MX inspection](#mx-inspection)). It is PHP's `indisposable:mx`:

```go
rule.Field(&f.Email, rule.Required, laraveldisposable.Indisposable{}.InspectMXRecords())
```

`Message` replaces the failure message for a disposable address. `:attribute` is the field's name, as in
`laraveldisposable.DefaultMessage`. The email rule's message for an invalid address stays the same.

```go
laraveldisposable.Indisposable{}.Message("Please use a permanent :attribute.")
```

Both return a copy of the rule with the option set; the value they are called on does not change. They
can be chained: `Indisposable{}.InspectMXRecords().Message("…")`.

## Checks from code

`laraveldisposable.From(ctx)` returns the service, PHP's `DisposableDomains` facade. The context must carry
the application, such as a request's context. `From` panics when the package is not installed.

```go
func isThrowaway(ctx context.Context, email string) bool {
	return laraveldisposable.From(ctx).IsDisposable(ctx, email)
}
```

| Call | Reports |
| --- | --- |
| `IsDisposable(ctx, email)` | The domain is on the list. |
| `IsDisposable(ctx, email, disposable.CheckMX())` | The domain, or one of its MX hosts, is on the list. |
| `IsNotDisposable(ctx, email)` and `IsIndisposable(ctx, email)` | The opposite of `IsDisposable`. |
| `Domains(ctx)` | A copy of the loaded list, without whitelisted entries. |

## Updating the list

The bundled list is the one the PHP package 3.0.1 ships, and it ages. `disposable:update` fetches the
sources in `DISPOSABLE_SOURCES`, merges them in order, writes the result to the storage file and publishes it to
the cache when caching is enabled.

```sh
go run . disposable:update
```

It prints:

```text
Fetching from source...
Saving response to storage...
Disposable domains list updated successfully.
```

and exits 0. Any failure exits 1 without the last line:

- With no sources, it says "No sources are configured: set DISPOSABLE_SOURCES." and writes nothing.
- When a source cannot be fetched or does not hold a JSON array of non-empty domains, nothing is written and
  the stored list stays as it was. The output names that source by position and reports its error category.
  This also applies to errors from custom fetchers. The source URL may carry credentials, so the command
  omits it. An empty result or a merged list over 8 MiB also aborts the update. The merged-size error applies
  to the combined list.
- When the file is saved but the cache cannot take the list, the save stays and the output says so. The
  process that ran the update keeps the saved list and skips the cache until one of its own writes reaches
  it again; other processes read the previous cached list until the next update succeeds.

The process that ran the update uses the new list at once. For other processes to refresh automatically,
set a positive refresh interval (one minute by default) and point them at the same storage file.
When they share an enabled cache, a reload prefers its entry and falls back to the file.
The writer flushes a temporary file in the same directory and renames it over the storage file.
Atomic replacement depends on the platform and filesystem.

Over a shared cache, `disposable:update` holds a lock on the cache store the list is published to, the
default store or the one `DISPOSABLE_CACHE_STORE` names. A second update that starts while one is running
exits 1 with "Another disposable:update is already running." The lock lasts ten minutes and is renewed
while the update runs.

The lock is a cooperation between updates, not a fence. An update that finds it lost before it saves
saves nothing, and one that finds it lost, or no longer to be checked, after it saved removes the
cached list and loads the storage file again, so every process reads the latest save. The lock cannot
order two updates that both reached their save: where the order of the lists matters, run the update
from one scheduler. A process that dies leaves the lock to expire.

The lock comes from the cache store: a store that is not shared between processes, such as the memory
store, stops two updates in one process only. On the discard store the update runs without a lock. A
failover store cannot hold the list and is refused: name one of its stores in `DISPOSABLE_CACHE_STORE`, or
disable the cache.

The application decides when the update runs. To run it daily, schedule it in `laravel.Options.Schedule`:

```go
laravel.Run(laravel.Options{
	Packages: []laravel.Package{laraveldisposable.New()},
	Schedule: func(ctx context.Context, s *schedule.Schedule) {
		s.Command("disposable:update").Daily()
	},
	// ...
})
```

## Settings

Settings come from environment variables. Defaults are in the second column.

| Variable | Default | Meaning |
| --- | --- | --- |
| `DISPOSABLE_SOURCES` | `https://cdn.jsdelivr.net/gh/disposable/disposable-email-domains@master/domains.json` | Comma-separated sources for `disposable:update`: http and https URLs, or local paths. Unset, blank, `null` and `empty` all select the default. |
| `DISPOSABLE_STORAGE` | `storage/framework/disposable_domains.json` | The file `disposable:update` writes. A relative path is relative to the application's base path. |
| `DISPOSABLE_WHITELIST` | empty | Comma-separated domains that are removed from the list. |
| `DISPOSABLE_INCLUDE_SUBDOMAINS` | `false` | A subdomain of a listed domain is disposable too. |
| `DISPOSABLE_CACHE_ENABLED` | `true` | Keep the list in the application's cache, shared between processes. |
| `DISPOSABLE_CACHE_STORE` | the application's default store | Another cache store, by name. |
| `DISPOSABLE_CACHE_KEY` | `disposable_email:domains` | The cache key. |
| `DISPOSABLE_CACHE_TTL` | `720h` | How long the cache keeps the list. |
| `DISPOSABLE_REFRESH_INTERVAL` | `1m` | How often a check reloads the list; `0` loads it once. |
| `DISPOSABLE_MX_TIMEOUT` | `5s` | The bound of one MX lookup. |

An invalid value stops the application at start. A cache store that does not exist, or is a failover store,
is found when it is first used: a check then reports it and reads the storage file, and the update exits 1.

The configure functions of `laraveldisposable.New` change the settings in code, after the package reads the
environment. `Config` has a field for each variable, plus `Fetcher` and `MXResolver`:

```go
laraveldisposable.New(func(cfg *laraveldisposable.Config) {
	cfg.Sources = []string{laraveldisposable.DefaultSource, "/etc/app/extra-domains.json"}
	cfg.Whitelist = []string{"example.org"}
})
```

## Where the list comes from

The service loads the list on the first check: from the cache when it is enabled and holds a valid list,
else from the storage file, else the bundled list. A cached value that is not a valid list is removed.

A storage file that is corrupt, empty or over 8 MiB is not used: the check falls back to the bundled list and
the error is reported once per run of the same message. A path that holds a directory reads as no storage file, as
in PHP; a FIFO or a device is reported. On Unix the file is opened with `O_NONBLOCK`, so a FIFO never waits
for a writer; a local read has no deadline. Loading never writes the cache; only an update or a save does, so a
process that reads an old storage file cannot replace a newer list for everyone.

A process whose cache write failed skips the cache from then on, until one of its own writes reaches it
again or the service is built again. An update in another process does not change that: such a process
reads its storage file, or the bundled list when it has none, until then.

The cache key is trusted: whoever can write it chooses the list, because a cached list comes before the
storage file. Give write access to the cache store only to the application and to what runs its updates.

## The whitelist and subdomains

A whitelist entry removes the matching domain from the list. Matching ignores case and normalizes domain
spellings. Suppose the list includes both `mailinator.com` and `sub.mailinator.com`.
With `DISPOSABLE_WHITELIST=mailinator.com`, an address at `mailinator.com` passes the domain check.
An address at `sub.mailinator.com` still fails because its exact domain has its own entry.

With `DISPOSABLE_INCLUDE_SUBDOMAINS=true`, a listed parent also rejects its subdomains. Whitelisting
`sub.mailinator.com` alone leaves `mailinator.com` on the list, so the parent still blocks
addresses at `sub.mailinator.com`. MX inspection can also reject an address whose mail host is listed.

## MX inspection

With `InspectMXRecords()` on the rule, or `disposable.CheckMX()` on a check, the service also looks up the MX
records of the email domain. When one of its mail hosts is on the list, or is a subdomain of a listed domain,
the address is disposable. This catches a domain whose mail a disposable service handles.

- A listed domain is decided without a lookup.
- The lookup asks for the absolute ASCII name of the domain, with its root dot. A domain that is not a valid
  name is not looked up.
- Each lookup gets a context that ends after `DISPOSABLE_MX_TIMEOUT` (5 seconds), and a service runs at
  most 64 at a time. The default resolver honours that deadline; a custom resolver that ignores its context
  is not stopped.
- A lookup that yields no usable records gives no MX verdict. The domain is still checked by its own
  name, so a listed domain is always rejected. Records a resolver returns together with an error are used.
- MX hosts are checked even when the email domain is whitelisted, as in PHP.

An address over 4096 bytes (`disposable.MaxEmailBytes`) fails the rule as an invalid address before the
email rule reads it. The framework reads the whole value once before that, to tell whether it is blank.

An inspection that reaches the resolver adds a DNS query to the validation: a listed domain, a domain that
is not a valid name and a saturated service skip it. It is off by default.

## Without Laravel

The `disposable` package checks addresses with no framework. `disposable.New()` with no options checks
against the bundled list and does no I/O until the first check:

```go
import disposable "github.com/bowerbird-si/laravel-go-disposable-domains"

domains, err := disposable.New()
if err != nil {
	return err
}
ctx := context.Background()
for _, domain := range []string{"yopmail.com", "example.com"} {
	fmt.Println(domain, domains.IsDisposable(ctx, "ada@"+domain))
}
// Prints:
// yopmail.com true
// example.com false
```

Options set what the Laravel package reads from the environment:

```go
domains, err := disposable.New(
	disposable.WithWhitelist("example.org"),
	disposable.WithIncludeSubdomains(true),
	disposable.WithStoragePath("/var/lib/app/disposable_domains.json"),
	disposable.WithSources(disposable.DefaultSource),
)
```

With a storage path, `domains.Update(ctx)` fetches the sources and saves the merged list, and returns the
number of entries. `WithCache` shares the list between processes through any store that implements
`disposable.Cache`. A `Domains` value is safe for concurrent use; build it once and share it.


In the Laravel adapter, nil `Config.Fetcher` and `Config.MXResolver` fields select the defaults.
In the core API, omit `WithFetcher` and `WithMXResolver` to get those defaults. Passing nil explicitly
to either core option returns an error.
