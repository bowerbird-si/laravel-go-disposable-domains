package laraveldisposable_test

import (
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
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

// signupApp builds an application with a /signup route and the package.
func signupApp(configure ...func(cfg *laraveldisposable.Config)) *laravel.App {
	cfg := laraveltest.Config()
	cfg.App.BasePath, _ = os.MkdirTemp("", "laraveldisposable-example")
	app, err := laravel.New(laravel.Options{
		Config:   cfg,
		Env:      config.NewEnv(nil),
		Packages: []laravel.Package{laraveldisposable.New(configure...)},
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
	if err != nil {
		panic(err)
	}
	return app
}

func post(app *laravel.App, email string) *httptest.ResponseRecorder {
	request := httptest.NewRequest("POST", "/signup", strings.NewReader(`{"email":`+strconv.Quote(email)+`}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response := httptest.NewRecorder()
	app.ServeHTTP(response, request)
	return response
}

// Example is the quick start: a signup form that rejects disposable addresses.
func Example() {
	app := signupApp()
	defer app.Close()

	for _, email := range []string{"ada@example.com", `"a@b"@yopmail.com`, "ada@yopmail.com", "not-an-email"} {
		fmt.Println(email, post(app, email).Code)
	}
	// Output:
	// ada@example.com 200
	// "a@b"@yopmail.com 422
	// ada@yopmail.com 422
	// not-an-email 422
}

// ExampleIndisposable_InspectMXRecords also rejects a domain whose mail is handled by a listed
// one, like PHP's indisposable:mx.
func ExampleIndisposable_InspectMXRecords() {
	resolver := disposable.MXResolverFunc(func(context.Context, string) ([]*net.MX, error) {
		return []*net.MX{{Host: "mx1.yopmail.com."}}, nil
	})
	app := signupApp(func(cfg *laraveldisposable.Config) { cfg.MXResolver = resolver })
	defer app.Close()

	ctx := app.Context(context.Background())
	fmt.Println(laraveldisposable.From(ctx).IsDisposable(ctx, "ada@forwarder.example"))
	fmt.Println(laraveldisposable.From(ctx).IsDisposable(ctx, "ada@forwarder.example", disposable.CheckMX()))
	// Output:
	// false
	// true
}

// ExampleNew whitelists a domain and matches subdomains through a configure function.
func ExampleNew() {
	app := signupApp(func(cfg *laraveldisposable.Config) {
		cfg.Whitelist = []string{"yopmail.com"}
		cfg.IncludeSubdomains = true
	})
	defer app.Close()

	ctx := app.Context(context.Background())
	fmt.Println(post(app, "ada@yopmail.com").Code)
	fmt.Println(laraveldisposable.From(ctx).IsDisposable(ctx, "ada@sub.mailinator.com"))
	fmt.Println(laraveldisposable.From(ctx).Whitelist())
	// Output:
	// 200
	// true
	// [yopmail.com]
}

// Example_update runs disposable:update against a local list, as a scheduler would once a day.
func Example_update() {
	dir, err := os.MkdirTemp("", "laraveldisposable-example")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	source := filepath.Join(dir, "list.json")
	if err := os.WriteFile(source, []byte(`["throwaway.example"]`), 0o644); err != nil {
		panic(err)
	}
	base := filepath.Join(dir, "app")
	app := signupApp(func(cfg *laraveldisposable.Config) {
		cfg.Sources = []string{source}
		cfg.StoragePath = filepath.Join(base, "storage", "disposable_domains.json")
	})
	defer app.Close()

	var out strings.Builder
	err = app.Call(app.Context(context.Background()), console.New(nil, &out, &out), "disposable:update")
	fmt.Println(err)
	fmt.Println(strings.Contains(out.String(), "Disposable domains list updated successfully."))
	fmt.Println(post(app, "ada@throwaway.example").Code)
	// Output:
	// <nil>
	// true
	// 422
}
