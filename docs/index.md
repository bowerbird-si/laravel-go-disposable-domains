# laravel-go-disposable-domains

A validation rule for Laravel for Go that rejects email addresses on disposable domains, ported from
propaganistas/laravel-disposable-email.

The domain list ships with the module: 109,388 entries, the same file the PHP package 3.0.1 ships. The
`disposable:update` command refreshes it from the sources you configure. A whitelist, subdomain matching
and MX inspection work as in PHP, and the checks also run without Laravel.

| If you want to… | Read |
| --- | --- |
| Install the package, protect a form and update the list | [Getting started](getting-started.md) |
| Find the Go equivalent of a PHP call, and what behaves differently | [Migrating from PHP](migrating-from-php.md) |

Community package, not affiliated with Laravel.
