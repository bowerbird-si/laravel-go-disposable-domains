package laraveldisposable_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
	"github.com/bowerbird-si/laravel-go-disposable-domains/laraveldisposable"
)

type signupForm struct {
	Email string `json:"email"`
}

// Rules checks the address with the Indisposable rule alone.
func (f *signupForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Email, laraveldisposable.Indisposable{}))
}

// check runs the rule on an address and returns whether it passed and the messages.
func check(ctx context.Context, t *testing.T, email string, r validation.Rule) (bool, []string) {
	t.Helper()
	form := &signupForm{Email: email}
	errs, err := validation.Validate(ctx, form, rule.Field(&form.Email, r))
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	messages := errs.Messages("email")
	return len(messages) == 0, messages
}

const (
	disposableMessage = "The email field must not be a disposable email address."
	emailMessage      = "The email field must be a valid email address."
)

// The rule answers as PHP's rule object does for the addresses PHP handles, and rejects the
// spellings that passed both PHP rule forms.
func TestIndisposable(t *testing.T) {
	app, _ := newApp(t, nil)
	ctx := scoped(app)
	tests := []struct {
		email    string
		messages []string
		php      []string // what PHP 3.0.1's rule object answers; set when it differs
	}{
		{email: "ada@example.com"},
		{email: "ada@yopmail.com", messages: []string{disposableMessage}},
		{email: "ada@subdomain.mailinator.com"},
		{email: "not-an-email", messages: []string{emailMessage}},
		{email: "ada@", messages: []string{emailMessage}},
		{email: "ada@example.com.", messages: []string{emailMessage}},
		// Not implicit: a missing, null or blank value passes, as in PHP.
		{email: ""},
		{email: "   "},
		// PHP answered nothing for these: they passed.
		{email: `"a@b"@yopmail.com`, messages: []string{disposableMessage}, php: nil},
		{email: "ada@ＹＯＰＭＡＩＬ.com", messages: []string{disposableMessage}, php: nil},
		{email: "ada@yopmail。com", messages: []string{disposableMessage}, php: nil},
		{email: "ada@скала-уфмс.рф", messages: []string{disposableMessage}, php: nil},
	}
	for _, tt := range tests {
		t.Run(tt.email, func(t *testing.T) {
			passed, messages := check(ctx, t, tt.email, laraveldisposable.Indisposable{})
			if passed != (len(tt.messages) == 0) || !slices.Equal(messages, tt.messages) {
				t.Errorf("Indisposable{} on %q: passed %v with %q, want %q", tt.email, passed, messages, tt.messages)
			}
		})
	}

	// rule.Required makes the field mandatory; the Indisposable rule itself does not.
	form := &signupForm{}
	errs, err := validation.Validate(ctx, form, rule.Field(&form.Email, rule.Required, laraveldisposable.Indisposable{}))
	if err != nil {
		t.Fatal(err)
	}
	if got := errs.Messages("email"); len(got) != 1 || !strings.HasSuffix(got[0], "field is required.") {
		t.Errorf("a blank required field reports %q", got)
	}
}

// A value over disposable.MaxEmailBytes is not an address: it fails with the email rule's
// message, and the email rule itself never reads it. The address at the bound and the one over
// it differ by one byte of the local part and end at the same listed domain, and the framework's
// email rule accepts both: IDNA maps the soft hyphens away. So only this rule's bound tells
// them apart.
func TestIndisposableRejectsOversizedValues(t *testing.T) {
	app, _ := newApp(t, nil)
	ctx := scoped(app)
	long := strings.Repeat("a", disposable.MaxEmailBytes)
	for name, value := range map[string]any{
		"long local part":  long + "@yopmail.com",
		"long domain":      "ada@" + long + ".yopmail.com",
		"defined type":     address(long),
		"non-string value": []any{"array-value"},
	} {
		t.Run(name, func(t *testing.T) {
			passed, messages := checkValue(ctx, t, value, laraveldisposable.Indisposable{}.Message("must not show"))
			if passed || messages != emailMessage {
				t.Errorf("the rule answered %v with %q, want the email rule's message", passed, messages)
			}
		})
	}
	// A soft hyphen is two bytes: 2040 of them with "adaa@" and "yopmail.com" make exactly the bound.
	atBound := "adaa@" + strings.Repeat("\u00ad", (disposable.MaxEmailBytes-len("adaa@yopmail.com"))/2) + "yopmail.com"
	over := "a" + atBound
	for _, email := range []string{atBound, over} {
		if passed, _ := check(ctx, t, email, rule.Email); !passed {
			t.Fatalf("precondition: the framework's email rule refuses an address of %d bytes", len(email))
		}
	}
	if passed, messages := check(ctx, t, atBound, laraveldisposable.Indisposable{}); passed || !slices.Equal(messages, []string{disposableMessage}) {
		t.Errorf("an address of exactly MaxEmailBytes on a listed domain answered %v with %q, want the disposable message", passed, messages)
	}
	if passed, messages := check(ctx, t, over, laraveldisposable.Indisposable{}); passed || !slices.Equal(messages, []string{emailMessage}) {
		t.Errorf("an address of %d bytes answered %v with %q, want the email rule's message", len(over), passed, messages)
	}
}

// Message replaces the disposable message and leaves the email rule's message alone.
func TestIndisposableMessage(t *testing.T) {
	app, _ := newApp(t, nil)
	ctx := scoped(app)
	rule := laraveldisposable.Indisposable{}.Message("The :attribute is a throwaway address.")
	if _, messages := check(ctx, t, "ada@yopmail.com", rule); !slices.Equal(messages, []string{"The email is a throwaway address."}) {
		t.Errorf("a disposable address reports %q", messages)
	}
	if _, messages := check(ctx, t, "not-an-email", rule); !slices.Equal(messages, []string{emailMessage}) {
		t.Errorf("an invalid address reports %q, want the email rule's message", messages)
	}
}

// InspectMXRecords adds the MX hosts of the domain, PHP's indisposable:mx. A listed domain is
// decided without a lookup.
func TestIndisposableInspectMXRecords(t *testing.T) {
	var lookups []string
	resolver := disposable.MXResolverFunc(func(_ context.Context, name string) ([]*net.MX, error) {
		lookups = append(lookups, name)
		return []*net.MX{{Host: "mx1.yopmail.com."}}, nil
	})
	app, _ := newApp(t, nil, func(cfg *laraveldisposable.Config) { cfg.MXResolver = resolver })
	ctx := scoped(app)
	if passed, _ := check(ctx, t, "ada@forwarder.example", laraveldisposable.Indisposable{}); !passed {
		t.Error("the rule looked at MX records without InspectMXRecords")
	}
	if passed, _ := check(ctx, t, "ada@forwarder.example", laraveldisposable.Indisposable{}.InspectMXRecords()); passed {
		t.Error("a domain whose mail is handled by a listed host passed with InspectMXRecords")
	}
	base := laraveldisposable.Indisposable{}
	withMX := base.InspectMXRecords()
	withMessage := base.Message("Use an address you can keep.")
	if passed, _ := check(ctx, t, "ada@forwarder.example", base); !passed {
		t.Error("adding MX inspection changed the base rule")
	}
	if passed, _ := check(ctx, t, "ada@forwarder.example", withMessage); !passed {
		t.Error("the message option inherited MX inspection from a different copy")
	}
	if _, got := check(ctx, t, "ada@forwarder.example", withMX); !slices.Equal(got, []string{disposableMessage}) {
		t.Errorf("MX copy message = %q", got)
	}
	if _, got := check(ctx, t, "ada@yopmail.com", withMessage); !slices.Equal(got, []string{"Use an address you can keep."}) {
		t.Errorf("message copy failure = %q", got)
	}
	if _, got := check(ctx, t, "ada@yopmail.com", base); !slices.Equal(got, []string{disposableMessage}) {
		t.Errorf("base rule message changed to %q", got)
	}
	if lookups == nil || lookups[0] != "forwarder.example." { // The absolute name, with its root dot.
		t.Errorf("the resolver saw %v", lookups)
	}
	lookups = nil
	if passed, _ := check(ctx, t, "ada@yopmail.com", laraveldisposable.Indisposable{}.InspectMXRecords()); passed || len(lookups) != 0 {
		t.Errorf("a listed domain took a lookup (%v)", lookups)
	}
}

// A defined string type is read as its string, as the email rule reads it, and the field's
// label names the attribute.
type contactForm struct {
	Address address `json:"address"`
}

type address string

func (f *contactForm) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Address, laraveldisposable.Indisposable{}).Label("email address"))
}

func TestIndisposableDefinedStringTypeAndLabel(t *testing.T) {
	app, _ := newApp(t, nil)
	ctx := scoped(app)
	form := &contactForm{Address: address("ada@yopmail.com")}
	errs, err := validation.Validate(ctx, form)
	if err != nil {
		t.Fatal(err)
	}
	if got := errs.Messages("address"); !slices.Equal(got, []string{"The email address field must not be a disposable email address."}) {
		t.Errorf("a defined string type on a disposable domain reports %q", got)
	}
	form.Address = address("ada@example.com")
	if errs, err = validation.Validate(ctx, form); err != nil || len(errs) != 0 {
		t.Errorf("a defined string type on another domain does not pass: %v %v", errs, err)
	}
}

// The whole flow: a request is validated with the rule and a disposable address gets a 422.
func TestSignupRoute(t *testing.T) {
	cfg := laraveltest.Config()
	cfg.App.BasePath = t.TempDir()
	app, err := laravel.New(laravel.Options{
		Config:   cfg,
		Env:      config.NewEnv(nil),
		Packages: []laravel.Package{laraveldisposable.New()},
		Routes: laravel.Routes{Bare: func(route *routing.Router, _ *config.Config) {
			route.Post("/signup", func(r *web.Request) *web.Response {
				form, err := r.Validate[signupForm]()
				if err != nil {
					return web.Fail(err)
				}
				return web.Text("welcome " + form.Email)
			})
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	response := postJSON(t, app, "/signup", `{"email":"ada@yopmail.com"}`)
	if response.Code != 422 || !strings.Contains(response.Body.String(), disposableMessage) {
		t.Fatalf("a disposable address got %d %s", response.Code, response.Body.String())
	}
	if response := postJSON(t, app, "/signup", `{"email":"ada@example.com"}`); response.Code != 200 {
		t.Fatalf("another address got %d %s", response.Code, response.Body.String())
	}
}

// postJSON sends a JSON body to the application's route and returns the recorded response.
func postJSON(t *testing.T, app *laravel.App, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response := httptest.NewRecorder()
	app.ServeHTTP(response, request)
	return response
}

// A custom message through the framework's wrapper also works.
func TestIndisposableWithRuleMessage(t *testing.T) {
	app, _ := newApp(t, nil)
	if passed, messages := check(scoped(app), t, "ada@yopmail.com", rule.Message(laraveldisposable.Indisposable{}, "No.")); passed || !slices.Equal(messages, []string{"No."}) {
		t.Errorf("rule.Message reports %q", messages)
	}
}
