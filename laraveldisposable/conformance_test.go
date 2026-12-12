package laraveldisposable_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	laravel "go.laravel.com"
	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
	"github.com/bowerbird-si/laravel-go-disposable-domains/laraveldisposable"
)

// PHP is the oracle. The fixtures in testdata/conformance come from the Rust port, which runs
// the PHP package in a pinned image. This file runs every case through this port and compares
// the end state with PHP's, case by case.

type conformanceCase struct {
	ID       string         `json:"id"`
	Ability  string         `json:"ability"`
	Input    map[string]any `json:"input"`
	Expected map[string]any `json:"expected"`
}

// sourcesDir holds copies of the owner's local source files (its conformance/cases/sources).
const sourcesDir = "../testdata/sources/"

func TestConformance(t *testing.T) {
	seen := map[string]bool{}
	type tally struct{ equal, different int }
	counts := map[string]tally{}
	entries, err := os.ReadDir("../testdata/conformance")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".json") || name == "manifest.json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join("../testdata/conformance", name))
		if err != nil {
			t.Fatal(err)
		}
		var group struct {
			FormatVersion int               `json:"format_version"`
			Cases         []conformanceCase `json:"cases"`
		}
		if err := json.Unmarshal(data, &group); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if group.FormatVersion != 1 {
			t.Fatalf("%s: fixture format version %d; this runner knows version 1", name, group.FormatVersion)
		}
		for _, c := range group.Cases {
			seen[c.ID] = true
			t.Run(c.ID, func(t *testing.T) {
				got := normalise(t, runCase(t, c))
				known, recordedBefore := recorded[c.ID]
				mode := comparisonMode(c)
				count := counts[mode]
				if jsonEqual(got, c.Expected) {
					count.equal++
				} else {
					count.different++
				}
				counts[mode] = count
				switch {
				case jsonEqual(got, c.Expected):
					if recording {
						delete(recorded, c.ID)
					} else if recordedBefore {
						t.Errorf("%s is recorded as a difference but the port answers as PHP does: drop the entry", c.ID)
					}
				case recording:
					recorded[c.ID] = difference{Reason: differenceReasons[c.ID], Result: got}
				case !recordedBefore:
					t.Fatalf("%s (%s): the port differs from PHP and no difference is recorded\n got: %s\nphp: %s", c.ID, c.Ability, marshal(t, got), marshal(t, c.Expected))
				case !jsonEqual(got, known.Result):
					t.Fatalf("%s: the port's answer changed from the recorded difference\n got: %s\nwant: %s\n%s", c.ID, marshal(t, got), marshal(t, known.Result), known.Reason)
				}
			})
		}
	}
	for _, mode := range []string{"observed", "structural", "adapted"} {
		count := counts[mode]
		t.Logf("%s comparisons: %d equal, %d different", mode, count.equal, count.different)
	}
	if recording {
		record(t, recorded, seen)
		return
	}
	for id := range recorded {
		if !seen[id] {
			t.Errorf("%s records %s, which is not a fixture case", differenceFile, id)
		}
	}
}

// comparisonMode identifies cases that translate a PHP-only API or use substitute input.
func comparisonMode(c conformanceCase) string {
	switch c.Input["op"] {
	case "config_defaults", "provider_binding", "provider_publish_paths", "composer_discovery",
		"provider_boot", "rule_set_parameters":
		return "structural"
	case "mx_memoization", "cache_disabled":
		return "adapted"
	case "command_update":
		switch c.ID {
		case "command-update-non-array-sources-fails", "command-update-invalid-fetcher-fails",
			"command-update-fetch-failure-preserves-storage", "command-update-legacy-source-fallback":
			return "adapted"
		}
	case "validate":
		if _, ok := c.Input["rule"]; ok {
			return "adapted"
		}
	}
	return "observed"
}

// differenceFile lists, per fixture case, why the port answers differently from PHP and what
// it answers. The test checks every case against it; CONFORMANCE_RECORD=1 rewrites it after a
// deliberate change, and fails when a difference has no reason in differenceReasons.
const differenceFile = "testdata/differences.json"

type difference struct {
	Reason string         `json:"reason"`
	Result map[string]any `json:"result"`
}

var differenceReasons = map[string]string{
	"config-defaults":                                      "Structural comparison: PHP names a fetcher class; the port's default fetcher is a value of the Fetcher type, and the runner reports that type's name.",
	"config-provider-binding":                              "Structural comparison: PHP resolved a container alias and a class name to one object. The port registers the service once as *disposable.Domains so the runner compares typed service resolution and From(ctx).",
	"config-provider-publish-tag":                          "Laravel for Go has no config file to publish: the settings come from environment variables.",
	"config-provider-composer-discovery":                   "Laravel for Go has no provider auto-discovery: the application lists the package in laravel.Options.Packages.",
	"config-provider-boot":                                 "Laravel for Go has no string rule names to extend; the typed Indisposable rule takes the place of the string rule.",
	"fetcher-default-null-url":                             "PHP threw InvalidArgumentException; the port returns an error wrapping ErrUnsupportedSource.",
	"fetcher-default-empty-url":                            "PHP threw InvalidArgumentException; the port returns an error wrapping ErrUnsupportedSource.",
	"fetcher-default-missing-file":                         "PHP threw UnexpectedValueException; the port returns an error wrapping ErrFetch and the file error.",
	"fetcher-default-invalid-json":                         "The Go fetcher returns the raw bytes and the package's Parse refuses them with ErrInvalidList; PHP's fetcher threw UnexpectedValueException.",
	"fetcher-default-empty-array":                          "Both refuse an empty array, reported differently: PHP's fetcher threw UnexpectedValueException, the port's Parse returns an error wrapping ErrEmptyList.",
	"fetcher-default-json-object":                          "The Go fetcher returns the raw bytes and the package's Parse refuses anything but an array of strings with ErrInvalidList; PHP's fetcher threw a TypeError after its checks.",
	"fetcher-default-mixed-array":                          "The Go fetcher returns the raw bytes and the package's Parse accepts only strings; PHP's fetcher returned the number and the null as they came.",
	"command-update-empty-sources-no-legacy":               "The port refuses an update without sources and writes nothing; PHP wrote an empty list and exited 0.",
	"command-update-non-array-sources-fails":               "Adapted comparison: a non-array sources value cannot be configured, sources being a typed list, so the case runs with the string as its one source. That source cannot be read and the stored list stays.",
	"command-update-legacy-source-fallback":                "The port has no legacy single-source key: without sources the command fails and writes nothing.",
	"command-update-invalid-fetcher-fails":                 "Adapted comparison: an invalid fetcher cannot be configured, any value of the Fetcher type implementing the contract, so the case runs with the default fetcher, which cannot read the source.",
	"command-update-fetch-failure-preserves-storage":       "A null source cannot be configured: an empty source is rejected at construction, before the application starts.",
	"command-update-second-source-fails-preserves-storage": "The command exits 1 and prints the error where PHP's exception escaped; the stored list stays.",
	"command-update-unwritable-storage-fails":              "The port creates a missing parent directory and saves the list; PHP could not write the file.",
	"matching-whitelist-uppercase-entry":                   "Whitelist entries match case-insensitively; PHP compared them as written.",
	"matching-domain-zero-falsy":                           "\"0\" is an ordinary domain for the port; PHP treated it as empty.",
	"matching-quoted-at-in-local-part":                     "The domain is the text after the last @; PHP took it after the first.",
	"matching-trailing-dot-domain":                         "One trailing root dot is removed before matching; PHP compared the dot.",
	"matching-unicode-idn-equivalent":                      "The domain is normalised to its ASCII form; PHP only lower-cased it.",
	"mx-memoization-and-resolver-reset":                    "Adapted comparison: MX answers are not memoised, and the resolver is fixed at construction, so another resolver means another service.",
	"cache-disabled-skips-cache":                           "A competing cache entry is seeded by the runner. The disabled adapter leaves it untouched and uses the bundled list.",
	"cache-save-and-flush":                                 "SaveToCache refuses an empty list with an error; PHP ignored it. The cached list stays in both.",
	"cache-empty-array-recovered":                          "Loads never refill the cache; PHP's bootstrap stored the storage list there.",
	"cache-invalid-string-recovered":                       "Loads never refill the cache; PHP's bootstrap stored the storage list there.",
	"cache-whitelist-bypassed-when-cached":                 "The whitelist is applied to a list read from the cache too; PHP skipped it there.",
	"storage-corrupt-json-error":                           "A corrupt storage file is reported as an error while the bundled list is used; PHP threw a TypeError on every request.",
	"storage-flush-removes-existing-file":                  "FlushStorage makes the next check reload the list; PHP kept the old list until bootstrap().",
	"storage-save-writes-file-and-evicts-cache":            "SaveToStorage uses the saved list at once and puts it in the cache; PHP only evicted the cache and waited for bootstrap().",
	"validation-full-width-spelling-at-listed-domain":      "The domain is taken after the last @ and normalised to ASCII, so the listed domain is caught; PHP let this spelling through.",
	"validation-quoted-local-part-at-listed-domain":        "The domain is taken after the last @, so the listed domain is caught; PHP let a quoted local part hide it.",
	"validation-unicode-spelling-at-listed-domain":         "The domain is normalised to its ASCII form, so the listed domain is caught; PHP let this spelling through.",
	"validation-inline-mx-on-rejects-front-domain":         "The rule carries DefaultMessage, an English sentence, where PHP reported the translation key validation.indisposable.",
	"validation-inline-mx-uppercase-param":                 "The rule carries DefaultMessage, an English sentence, where PHP reported the translation key validation.indisposable.",
	"validation-rule-object-inspect-mx-records":            "The rule carries DefaultMessage, an English sentence, where PHP reported the translation key validation.indisposable.",
	"validation-rule-object-disposable-default-message":    "The rule carries DefaultMessage, an English sentence, where PHP reported the translation key validation.indisposable.",
	"validation-string-rule-disposable":                    "The rule carries DefaultMessage, an English sentence, where PHP reported the translation key validation.indisposable.",
	"validation-uppercase-listed-domain":                   "The rule carries DefaultMessage, an English sentence, where PHP reported the translation key validation.indisposable.",
	"validation-rule-set-parameters-variants":              "Structural comparison: Laravel for Go rules take typed options, so InspectMXRecords() is the only parameter. It returns a copy of the rule, and the runner compares its result with the base rule before and after the call.",
}

// record writes the differences with their reasons, sorted by case.
func record(t *testing.T, recorded map[string]difference, seen map[string]bool) {
	t.Helper()
	ids := slices.Sorted(maps.Keys(recorded))
	for _, id := range ids {
		if recorded[id].Reason == "" {
			t.Errorf("%s: no reason in differenceReasons for a case the port answers differently", id)
		}
	}
	// json writes a map's keys in order, so the file diffs well.
	encoded, err := json.MarshalIndent(recorded, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(differenceFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(differenceFile, append(encoded, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

var (
	recorded = map[string]difference{}
	// recording is set with CONFORMANCE_RECORD=1: mismatches are written instead of failing.
	recording = os.Getenv("CONFORMANCE_RECORD") == "1"
)

func init() {
	data, err := os.ReadFile(differenceFile)
	if err != nil {
		if recording || errors.Is(err, os.ErrNotExist) {
			return
		}
		panic(err)
	}
	if err := json.Unmarshal(data, &recorded); err != nil {
		panic(err)
	}
}

func marshal(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// normalise rounds a result through JSON, so numbers and lists compare as decoded.
func normalise(t *testing.T, value any) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(marshal(t, value)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func text(in map[string]any, key string) string {
	s, _ := in[key].(string)
	return s
}

// stringsOf reads a JSON list of strings; anything else in the list becomes an empty string.
func stringsOf(value any) []string {
	items, _ := value.([]any)
	var out []string
	for _, item := range items {
		s, _ := item.(string)
		out = append(out, s)
	}
	return out
}

// strList keeps an empty list an empty list: JSON would make a nil slice null.
func strList(items []string) []string {
	if items == nil {
		return []string{}
	}
	return items
}

// fewOrBundled is the fixture's convention for a list that may be the whole bundled list.
func fewOrBundled(items []string) any {
	if len(items) <= 10 {
		return strList(items)
	}
	return "<BUNDLED>"
}

// stubResolver answers per domain with the PHP-shaped records of a case.
func stubResolver(records map[string]any) disposable.MXResolverFunc {
	return func(_ context.Context, name string) ([]*net.MX, error) {
		items, _ := records[strings.TrimSuffix(name, ".")].([]any) // The service asks for the absolute name.
		var hosts []*net.MX
		for _, item := range items {
			if record, ok := item.(map[string]any); ok && record["type"] == "MX" {
				pri, _ := record["pri"].(float64)
				target, _ := record["target"].(string)
				hosts = append(hosts, &net.MX{Host: target, Pref: uint16(pri)})
			}
		}
		return hosts, nil
	}
}

// core builds the framework-free service the way a case configures PHP: a storage file, a
// whitelist, subdomain matching and an MX resolver, without a cache.
func core(t *testing.T, in map[string]any) *disposable.Domains {
	t.Helper()
	opts := []disposable.Option{disposable.WithRefreshInterval(0)}
	if in["storage_domains"] != nil {
		path := filepath.Join(t.TempDir(), "disposable_domains.json")
		if err := os.WriteFile(path, []byte(marshal(t, in["storage_domains"])), 0o644); err != nil {
			t.Fatal(err)
		}
		opts = append(opts, disposable.WithStoragePath(path))
	}
	if in["whitelist"] != nil {
		opts = append(opts, disposable.WithWhitelist(stringsOf(in["whitelist"])...))
	}
	if sub, ok := in["include_subdomains"].(bool); ok {
		opts = append(opts, disposable.WithIncludeSubdomains(sub))
	}
	if in["mx_records"] != nil {
		opts = append(opts, disposable.WithMXResolver(stubResolver(in["mx_records"].(map[string]any))))
	}
	d, err := disposable.New(opts...)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func verdict(ctx context.Context, d *disposable.Domains, email string) map[string]any {
	return map[string]any{
		"is_disposable":     d.IsDisposable(ctx, email),
		"is_not_disposable": d.IsNotDisposable(ctx, email),
		"is_indisposable":   d.IsIndisposable(ctx, email),
	}
}

// cachedList reads the list the application's default cache holds, or nil.
func cachedList(ctx context.Context) any {
	value, ok, err := cache.Get[[]string](ctx, disposable.DefaultCacheKey)
	if err != nil {
		return map[string]string{"error": "cache read or decode failed"}
	}
	if !ok {
		return nil
	}
	return value
}

// putCache stores what a case stored in PHP's cache: a list, or an invalid value.
func putCache(t *testing.T, ctx context.Context, value any) {
	t.Helper()
	if err := cache.Put(ctx, disposable.DefaultCacheKey, value, time.Hour); err != nil {
		t.Fatal(err)
	}
}

// lines are the non-empty lines of a command's output without the console's markers, with
// local paths spelled as the fixtures spell them.
func lines(output string) []string {
	var out []string
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimLeftFunc(strings.TrimSpace(line), func(r rune) bool { return !unicode.IsLetter(r) })
		if line != "" {
			out = append(out, strings.ReplaceAll(line, sourcesDir, "<CASES>/sources/"))
		}
	}
	return strList(out)
}

// fileContents reads a storage file as the fixtures do: the decoded JSON, or null.
func fileContents(t *testing.T, path string) any {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(data) {
		return string(data)
	}
	return json.RawMessage(data)
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// errorName names the sentinel an error wraps, in place of PHP's exception class.
func errorName(err error) string {
	for sentinel, name := range map[error]string{
		disposable.ErrUnsupportedSource: "ErrUnsupportedSource",
		disposable.ErrFetch:             "ErrFetch",
		disposable.ErrInvalidList:       "ErrInvalidList",
		disposable.ErrEmptyList:         "ErrEmptyList",
		disposable.ErrTooLarge:          "ErrTooLarge",
	} {
		if errors.Is(err, sentinel) {
			return "disposable." + name
		}
	}
	return "error"
}

func runCase(t *testing.T, c conformanceCase) map[string]any {
	in := c.Input
	ctx := context.Background()
	noCache := map[string]string{"DISPOSABLE_CACHE_ENABLED": "false"}
	switch in["op"] {
	case "config_defaults":
		// Observe default cache wiring on an untouched default application (default store "memory").
		app, _ := newApp(t, nil)
		sctx := scoped(app)
		d := laraveldisposable.From(sctx)
		putCache(t, sctx, []string{"from-default-cache.example"})
		loaded := d.Domains(sctx)
		// Also verify the live service follows app.Config().Cache.Store when DISPOSABLE_CACHE_STORE is unset.
		raw := cache.NewMemoryStore()
		counting := &countingStore{Store: raw}
		cfg := laraveltest.Config()
		cfg.App.BasePath = t.TempDir()
		cfg.Cache.Store = "counting"
		cApp, err := laravel.New(laravel.Options{
			Config: cfg,
			Env:    config.NewEnv(nil),
			Packages: []laravel.Package{
				namedStorePackage{name: "counting", store: counting},
				laraveldisposable.New(),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cApp.Close() })
		if err := raw.Put(ctx, cfg.Cache.Prefix+d.CacheKey(), []byte(`["from-counting-default.example"]`), time.Hour); err != nil {
			t.Fatal(err)
		}
		cLoaded := laraveldisposable.From(scoped(cApp)).Domains(scoped(cApp))
		cacheEnabled := slices.Equal(loaded, []string{"from-default-cache.example"}) &&
			slices.Equal(cLoaded, []string{"from-counting-default.example"}) &&
			counting.ops.Load() > 0
		cacheStore := ""
		if cacheEnabled {
			cacheStore = app.Config().Cache.Store
		}
		// Observe the registered service's default fetcher live via disposable:update on a local fixture.
		fetchApp, _ := newApp(t, map[string]string{
			"DISPOSABLE_CACHE_ENABLED": "false",
			"DISPOSABLE_SOURCES":       sourcesDir + "source_a.json",
		})
		if out, code := runCommand(t, fetchApp, "disposable:update"); code != 0 {
			t.Fatalf("default fetcher failed to update from local fixture: exit %d: %s", code, out)
		}
		fetcherName := ""
		if fetched := laraveldisposable.From(scoped(fetchApp)).Domains(scoped(fetchApp)); len(fetched) > 0 && len(fetched) <= 10 {
			fetcherName = "*disposable.DefaultFetcher"
		}
		return map[string]any{
			"sources":                          strList(d.Sources()),
			"fetcher":                          fetcherName,
			"storage_relative_to_storage_path": strings.TrimPrefix(d.StoragePath(), app.Config().App.StoragePath()+string(os.PathSeparator)),
			"whitelist":                        strList(d.Whitelist()),
			"include_subdomains":               d.IncludeSubdomains(),
			"cache":                            map[string]any{"enabled": cacheEnabled, "store": cacheStore, "key": d.CacheKey()},
		}
	case "provider_binding":
		app, _ := newApp(t, nil)
		sctx := scoped(app)
		byType, byFacade := laravel.ServicesOf[*disposable.Domains](sctx), laraveldisposable.From(sctx)
		return map[string]any{
			"alias_class":   fmt.Sprintf("%T", byFacade),
			"class_class":   fmt.Sprintf("%T", byType),
			"same_instance": byType == byFacade,
		}
	case "facade_check":
		app, _ := newApp(t, nil)
		return verdict(scoped(app), laraveldisposable.From(scoped(app)), text(in, "email"))
	case "accessor_storage_path":
		app, _ := newApp(t, nil)
		defaults := laraveldisposable.DefaultConfig(config.NewEnv(nil), app.Config().App).StoragePath
		updated, err := disposable.New(disposable.WithStoragePath(text(in, "new_path")))
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"initial_matches_config": laraveldisposable.From(scoped(app)).StoragePath() == defaults, "updated": updated.StoragePath()}
	case "accessor_cache_key":
		app, _ := newApp(t, nil)
		updated, err := disposable.New(disposable.WithCacheKey(text(in, "new_key")))
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"initial": laraveldisposable.From(scoped(app)).CacheKey(), "updated": updated.CacheKey()}
	case "accessor_whitelist":
		app, _ := newApp(t, nil)
		updated, err := disposable.New(disposable.WithWhitelist(stringsOf(in["whitelist"])...))
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"initial": strList(laraveldisposable.From(scoped(app)).Whitelist()), "updated": strList(updated.Whitelist())}
	case "accessor_include_subdomains":
		app, _ := newApp(t, nil)
		updated, err := disposable.New(disposable.WithIncludeSubdomains(in["value"] == true))
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{"initial": laraveldisposable.From(scoped(app)).IncludeSubdomains(), "updated": updated.IncludeSubdomains()}
	case "construct_null_cache":
		d := core(t, in)
		return map[string]any{"domains_count": len(d.Domains(ctx)), "yopmail_disposable": d.IsDisposable(ctx, "example@yopmail.com")}
	case "provider_publish_paths":
		app, _ := newApp(t, noCache)
		_, exit := runCommand(t, app, "vendor:publish", "disposable-email")
		return map[string]any{"publish_exit_code": exit}
	case "composer_discovery":
		cfg := laraveltest.Config()
		cfg.App.BasePath = t.TempDir()
		app, err := laravel.New(laravel.Options{Config: cfg})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { app.Close() })
		return map[string]any{"command_discovered": updateDescription(t, app) != ""}
	case "provider_boot":
		app, _ := newApp(t, noCache)
		sctx := scoped(app)
		description := updateDescription(t, app)
		// The framework's field builder takes typed rules. There is no string
		// registration to query, so report the actual rule type and its behavior.
		typedRule := laraveldisposable.Indisposable{}
		return map[string]any{
			"rule_type":           fmt.Sprintf("%T", typedRule),
			"clean_passes":        passes(t, sctx, "example@gmail.com", typedRule),
			"disposable_passes":   passes(t, sctx, "example@yopmail.com", typedRule),
			"command_registered":  description != "",
			"command_description": description,
		}
	case "bundled_summary":
		app, _ := newApp(t, noCache)
		domains := laraveldisposable.From(scoped(app)).Domains(scoped(app))
		raw, err := os.ReadFile("../data/domains.json")
		if err != nil {
			t.Fatal(err)
		}
		bundled, err := disposable.Parse(raw)
		if err != nil || !slices.Equal(domains, bundled) {
			t.Fatalf("the loaded list differs from the bundled bytes: %v", err)
		}
		return map[string]any{
			"count": len(domains), "sha256": fmt.Sprintf("%x", sha256.Sum256(raw)),
			"contains_yopmail": slices.Contains(domains, "yopmail.com"), "contains_mailinator": slices.Contains(domains, "mailinator.com"),
			"contains_mail_mailinator": slices.Contains(domains, "mail.mailinator.com"), "contains_punycode_yahoo": slices.Contains(domains, "account.xn--yaho-sqa.com"),
			"contains_gmail": slices.Contains(domains, "gmail.com"),
		}
	case "check_email":
		return verdict(ctx, core(t, in), text(in, "email"))
	case "get_domains_filtered":
		return map[string]any{"domains": strList(core(t, in).Domains(ctx))}
	case "check_mx":
		d := core(t, in)
		email := text(in, "email")
		return map[string]any{
			"is_disposable_without_mx":  d.IsDisposable(ctx, email),
			"is_disposable_with_mx":     d.IsDisposable(ctx, email, disposable.CheckMX()),
			"is_not_disposable_with_mx": d.IsNotDisposable(ctx, email, disposable.CheckMX()),
			"is_indisposable_with_mx":   d.IsIndisposable(ctx, email, disposable.CheckMX()),
		}
	case "mx_memoization":
		var first, second int
		listed := disposable.MXResolverFunc(func(context.Context, string) ([]*net.MX, error) {
			first++
			return []*net.MX{{Host: "mx.yopmail.com"}}, nil
		})
		clean := disposable.MXResolverFunc(func(context.Context, string) ([]*net.MX, error) {
			second++
			return []*net.MX{{Host: "mx.clean.example"}}, nil
		})
		d, err := disposable.New(disposable.WithRefreshInterval(0), disposable.WithMXResolver(listed))
		if err != nil {
			t.Fatal(err)
		}
		// PHP swaps the resolver on the live object; the port builds a new service for it.
		other, err := disposable.New(disposable.WithRefreshInterval(0), disposable.WithMXResolver(clean))
		if err != nil {
			t.Fatal(err)
		}
		return map[string]any{
			"first":              d.IsDisposable(ctx, "a@memo.example", disposable.CheckMX()),
			"second":             d.IsDisposable(ctx, "b@memo.example", disposable.CheckMX()),
			"calls_before_reset": first,
			"after_reset":        other.IsDisposable(ctx, "a@memo.example", disposable.CheckMX()),
			"calls_after_reset":  second,
		}
	case "storage_load_precedence":
		d := core(t, in)
		return map[string]any{
			"domains":                    strList(d.Domains(ctx)),
			"custom_disposable":          d.IsDisposable(ctx, "a@"+stringsOf(in["storage_domains"])[0]),
			"bundled_yopmail_disposable": d.IsDisposable(ctx, "a@yopmail.com"),
		}
	case "storage_save_evicts_cache":
		app, _ := newApp(t, nil)
		sctx := scoped(app)
		putCache(t, sctx, stringsOf(in["initial_cache"]))
		d := laraveldisposable.From(sctx)
		before := strList(d.Domains(sctx))
		err := d.SaveToStorage(sctx, stringsOf(in["save_domains"]))
		inMemoryBefore := strList(d.Domains(sctx))
		_ = d.Bootstrap(sctx)
		return map[string]any{
			"before_save_domains":        before,
			"save_succeeded":             err == nil,
			"file_contents":              fileContents(t, d.StoragePath()),
			"cache_after_save":           cachedList(sctx),
			"in_memory_before_bootstrap": inMemoryBefore,
			"in_memory_after_bootstrap":  strList(d.Domains(sctx)),
		}
	case "storage_flush_existing":
		d := core(t, map[string]any{"storage_domains": []any{"temp.example"}})
		if !slices.Contains(d.Domains(ctx), "temp.example") {
			t.Fatal("the stored list was not loaded before the flush")
		}
		existed := fileExists(d.StoragePath())
		if err := d.FlushStorage(); err != nil {
			t.Fatal(err)
		}
		return map[string]any{"existed_before": existed, "exists_after": fileExists(d.StoragePath()), "in_memory_after_flush": fewOrBundled(d.Domains(ctx))}
	case "storage_flush_missing":
		d, err := disposable.New(disposable.WithStoragePath(filepath.Join(t.TempDir(), "disposable_domains.json")), disposable.WithRefreshInterval(0))
		if err != nil {
			t.Fatal(err)
		}
		if err := d.FlushStorage(); err != nil {
			t.Fatal(err)
		}
		return map[string]any{"exists_after": fileExists(d.StoragePath())}
	case "cache_load_precedence":
		app, base := newApp(t, nil)
		storageFile(t, base, marshal(t, in["storage_domains"]))
		sctx := scoped(app)
		putCache(t, sctx, stringsOf(in["cache_domains"]))
		return map[string]any{"domains": strList(laraveldisposable.From(sctx).Domains(sctx))}
	case "cache_disabled":
		raw := cache.NewMemoryStore()
		counting := &countingStore{Store: raw}
		cfg := laraveltest.Config()
		cfg.App.BasePath = t.TempDir()
		cfg.Cache.Store = "counting"
		app, err := laravel.New(laravel.Options{
			Config: cfg,
			Env:    config.NewEnv(noCache),
			Packages: []laravel.Package{
				namedStorePackage{name: "counting", store: counting},
				laraveldisposable.New(),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { app.Close() })
		sctx := scoped(app)
		if err := raw.Put(ctx, cfg.Cache.Prefix+disposable.DefaultCacheKey, []byte(`["competing.example"]`), time.Hour); err != nil {
			t.Fatal(err)
		}
		domains := laraveldisposable.From(sctx).Domains(sctx)
		if ops := counting.ops.Load(); ops != 0 {
			t.Fatalf("disabled cache still performed %d cache store operations during Domains()", ops)
		}
		return map[string]any{"cache_entry": cachedList(sctx), "contains_yopmail": slices.Contains(domains, "yopmail.com")}
	case "cache_save_and_flush":
		app, _ := newApp(t, nil)
		sctx := scoped(app)
		d := laraveldisposable.From(sctx)
		if err := d.FlushCache(sctx); err != nil {
			t.Fatal(err)
		}
		afterFlush := cachedList(sctx)
		if err := d.SaveToCache(sctx, stringsOf(in["domains"])); err != nil {
			t.Fatal(err)
		}
		afterSave := cachedList(sctx)
		if err := d.SaveToCache(sctx, []string{}); err == nil {
			t.Fatal("SaveToCache accepted an empty list")
		}
		afterEmpty := cachedList(sctx)
		if err := d.FlushCache(sctx); err != nil {
			t.Fatal(err)
		}
		return map[string]any{"after_initial_flush": afterFlush, "after_save": afterSave, "after_empty_save": afterEmpty, "empty_save_error": true, "after_second_flush": cachedList(sctx)}
	case "cache_invalid_recovery":
		app, base := newApp(t, nil)
		storageFile(t, base, marshal(t, in["storage_domains"]))
		sctx := scoped(app)
		putCache(t, sctx, in["invalid_value"])
		domains := strList(laraveldisposable.From(sctx).Domains(sctx))
		return map[string]any{"domains": domains, "cached_after_bootstrap": cachedList(sctx)}
	case "cache_whitelist_bypass":
		app, _ := newApp(t, map[string]string{"DISPOSABLE_WHITELIST": strings.Join(stringsOf(in["whitelist"]), ",")})
		sctx := scoped(app)
		putCache(t, sctx, stringsOf(in["cache_domains"]))
		d := laraveldisposable.From(sctx)
		return map[string]any{"domains": strList(d.Domains(sctx)), "yopmail_disposable": d.IsDisposable(sctx, "a@yopmail.com")}
	case "cache_named_store":
		secondary := cache.NewMemoryStore()
		cfg := laraveltest.Config()
		cfg.App.BasePath = t.TempDir()
		app, err := laravel.New(laravel.Options{
			Config: cfg,
			Env:    config.NewEnv(map[string]string{"DISPOSABLE_CACHE_STORE": "secondary"}),
			Packages: []laravel.Package{
				namedStorePackage{name: "secondary", store: secondary},
				laraveldisposable.New(),
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { app.Close() })
		sctx := scoped(app)
		if err := secondary.Put(ctx, cfg.Cache.Prefix+disposable.DefaultCacheKey, []byte(`["from-secondary.example"]`), time.Hour); err != nil {
			t.Fatal(err)
		}
		return map[string]any{"domains": strList(laraveldisposable.From(sctx).Domains(sctx)), "default_store_value": cachedList(sctx)}
	case "storage_corrupt_json":
		app, base := newApp(t, noCache)
		storageFile(t, base, `{corrupt json`)
		err := laraveldisposable.From(scoped(app)).Bootstrap(scoped(app))
		if err == nil {
			return map[string]any{"error": nil}
		}
		return map[string]any{"error": errorName(err)}
	case "fetcher_default":
		fetcher, err := disposable.NewDefaultFetcher()
		if err != nil {
			t.Fatal(err)
		}
		source, _ := in["source"].(string)
		if strings.HasPrefix(source, "sources/") {
			source = sourcesDir + strings.TrimPrefix(source, "sources/")
		}
		data, err := fetcher.Fetch(ctx, source)
		if err != nil {
			return map[string]any{"ok": false, "domains": nil, "error_class": errorName(err), "error_message": strings.ReplaceAll(err.Error(), sourcesDir, "<CASES>/sources/")}
		}
		domains, err := disposable.Parse(data)
		if err != nil {
			return map[string]any{"ok": false, "domains": nil, "error_class": errorName(err), "error_message": err.Error()}
		}
		return map[string]any{"ok": true, "domains": strList(domains), "error_class": nil, "error_message": nil}
	case "command_update":
		return runUpdate(t, in)
	case "validate":
		return runValidate(t, in)
	case "rule_set_parameters":
		app, _ := newApp(t, noCache, func(cfg *laraveldisposable.Config) {
			cfg.MXResolver = disposable.MXResolverFunc(func(context.Context, string) ([]*net.MX, error) {
				return []*net.MX{{Host: "yopmail.com."}}, nil
			})
		})
		base := laraveldisposable.Indisposable{}
		return map[string]any{
			"default":           !passes(t, scoped(app), "a@front.example", base),
			"inspect_mx":        !passes(t, scoped(app), "a@front.example", base.InspectMXRecords()),
			"base_after_option": !passes(t, scoped(app), "a@front.example", base),
		}
	}
	t.Fatalf("unknown op %v", in["op"])
	return nil
}

// namedStorePackage registers an in-memory cache store under a name.
type namedStorePackage struct {
	name  string
	store cache.Store
}

func (p namedStorePackage) Register(app *laravel.Registrar) error {
	app.CacheStore(p.name, p.store)
	return nil
}

// countingStore wraps a cache.Store and counts every store operation.
type countingStore struct {
	cache.Store
	ops atomic.Int64
}

func (s *countingStore) Get(ctx context.Context, key string) ([]byte, error) {
	s.ops.Add(1)
	return s.Store.Get(ctx, key)
}

func (s *countingStore) Put(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	s.ops.Add(1)
	return s.Store.Put(ctx, key, value, ttl)
}

func (s *countingStore) CompareAndSwap(ctx context.Context, key string, old, value []byte, ttl time.Duration) (bool, error) {
	s.ops.Add(1)
	return s.Store.CompareAndSwap(ctx, key, old, value, ttl)
}

func (s *countingStore) Increment(ctx context.Context, key string, by int64) (int64, bool, error) {
	s.ops.Add(1)
	return s.Store.Increment(ctx, key, by)
}

func (s *countingStore) Forget(ctx context.Context, key string) error {
	s.ops.Add(1)
	return s.Store.Forget(ctx, key)
}

func (s *countingStore) Flush(ctx context.Context) error {
	s.ops.Add(1)
	return s.Store.Flush(ctx)
}

func (s *countingStore) AcquireLock(ctx context.Context, name, owner string, ttl time.Duration) (bool, error) {
	s.ops.Add(1)
	return s.Store.AcquireLock(ctx, name, owner, ttl)
}

func (s *countingStore) ReleaseLock(ctx context.Context, name, owner string) (bool, error) {
	s.ops.Add(1)
	return s.Store.ReleaseLock(ctx, name, owner)
}

func (s *countingStore) LockOwner(ctx context.Context, name string) (string, error) {
	s.ops.Add(1)
	return s.Store.LockOwner(ctx, name)
}

// updateDescription reads the command description from the live application's command list.
func updateDescription(t *testing.T, app *laravel.App) string {
	output, code := runCommand(t, app, "list")
	if code != 0 {
		t.Fatalf("listing commands: exit %d: %s", code, output)
	}
	for line := range strings.SplitSeq(output, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "disposable:update "); ok {
			return strings.TrimSpace(rest)
		}
	}
	return ""
}

// runUpdate replays a disposable:update case and reports the end state as PHP's generator
// does: output lines, exit code, the storage file and the list in use.
func runUpdate(t *testing.T, in map[string]any) map[string]any {
	vars := map[string]string{"DISPOSABLE_CACHE_ENABLED": "false"}
	if sources, ok := in["sources"].([]any); ok && len(sources) > 0 && !slices.Contains(sources, nil) {
		var local []string
		for _, source := range sources {
			// The owner's local files; anything else is a source the case spells out.
			if strings.HasPrefix(source.(string), "sources/") {
				local = append(local, sourcesDir+strings.TrimPrefix(source.(string), "sources/"))
			} else {
				local = append(local, source.(string))
			}
		}
		vars["DISPOSABLE_SOURCES"] = strings.Join(local, ",")
	}
	// The storage file is this test's, so the case's existing list is there before the
	// application is built, whether or not the build succeeds.
	base := t.TempDir()
	path := filepath.Join(base, "missing-parent", "disposable_domains.json")
	if in["unwritable_storage"] != true {
		path = filepath.Join(base, "storage", "framework", "disposable_domains.json")
	}
	vars["DISPOSABLE_STORAGE"] = path
	if in["initial_storage"] != nil {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(marshal(t, in["initial_storage"])), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	configure := func(cfg *laraveldisposable.Config) {
		sources, _ := in["sources"].([]any)
		switch {
		case in["legacy_source"] != nil, sources != nil && len(sources) == 0:
			cfg.Sources = []string{}
		case slices.Contains(sources, nil):
			cfg.Sources = []string{""}
		case in["sources"] == "not-an-array":
			cfg.Sources = []string{"not-an-array"}
		}
		if in["fetcher"] == "custom" {
			cfg.Fetcher = disposable.FetcherFunc(func(_ context.Context, source string) ([]byte, error) {
				return []byte(`["` + source + `"]`), nil
			})
		}
	}
	app, _, err := buildApp(t, vars, configure)
	if err != nil {
		// A configuration PHP rejects at run time is rejected here at construction: no
		// application starts, so no list is in use. The file is inspected all the same.
		return map[string]any{
			"description": nil, "exit_code": nil,
			"exception_class": "rejected at construction", "exception_message": err.Error(),
			"output_lines": []string{}, "storage_exists": fileExists(path), "storage_contents": fileContents(t, path),
			"active_domains_count": nil, "active_domains": nil,
		}
	}
	output, code := runCommand(t, app, "disposable:update")
	active := laraveldisposable.From(scoped(app)).Domains(scoped(app))
	return map[string]any{
		"description":          updateDescription(t, app),
		"exit_code":            code,
		"exception_class":      nil,
		"exception_message":    nil,
		"output_lines":         lines(output),
		"storage_exists":       fileExists(path),
		"storage_contents":     fileContents(t, path),
		"active_domains_count": len(active),
		"active_domains":       fewOrBundled(active),
	}
}

// anyForm holds whatever value a validation case sends.
type anyForm struct {
	Email any `json:"email"`
}

// checkValue reports whether the rule accepts the value, and the first message when not.
func checkValue(ctx context.Context, t *testing.T, value any, r validation.Rule) (bool, string) {
	t.Helper()
	form := &anyForm{Email: value}
	errs, err := validation.Validate(ctx, form, rule.Field(&form.Email, r))
	if err != nil {
		t.Fatal(err)
	}
	messages := errs.Messages("email")
	if len(messages) == 0 {
		return true, ""
	}
	return false, messages[0]
}

func passes(t *testing.T, ctx context.Context, email string, r validation.Rule) bool {
	t.Helper()
	ok, _ := checkValue(ctx, t, email, r)
	return ok
}

// runValidate replays a validation case: PHP's string rules and its rule object become the
// typed rule, with MX inspection where the parameter or the method turns it on.
func runValidate(t *testing.T, in map[string]any) map[string]any {
	var configure func(cfg *laraveldisposable.Config)
	if in["mx_records"] != nil {
		resolver := stubResolver(in["mx_records"].(map[string]any))
		configure = func(cfg *laraveldisposable.Config) { cfg.MXResolver = resolver }
	}
	app, _ := newApp(t, map[string]string{"DISPOSABLE_CACHE_ENABLED": "false"}, configure)
	mx := in["rule"] == "indisposable:mx" || in["rule"] == "indisposable:MX" || in["inspect_mx"] == true
	r := laraveldisposable.Indisposable{}
	if mx {
		r = r.InspectMXRecords()
	}
	if translation := text(in, "translation"); translation != "" {
		r = r.Message(translation)
	}
	value := in["value"]
	if in["omit_field"] == true {
		value = nil // A missing field: the rule is not implicit and passes.
	}
	ok, first := checkValue(scoped(app), t, value, r)
	return map[string]any{"passes": ok, "first_error": first}
}
