package laraveldisposable

import (
	"cmp"
	"context"
	"reflect"

	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// DefaultMessage is the Indisposable rule's failure message. PHP reported the translation key
// "validation.indisposable" and left the text to each application.
const DefaultMessage = "The :attribute field must not be a disposable email address."

// Indisposable rejects an email address whose domain is in the disposable list, PHP's
// Validation\Indisposable. The zero value is ready to use:
//
//	rule.Field(&form.Email, rule.Required, laraveldisposable.Indisposable{})
//
// The rule applies Laravel's email rule first and reports that rule's failure for an invalid
// address, so it needs no email rule beside it. A missing, null or blank value passes, as in
// PHP; add rule.Required for a mandatory field.
type Indisposable struct {
	mx      bool
	message string
}

// InspectMXRecords also checks the MX hosts of the address's domain, PHP's inspectMxRecords()
// and the indisposable:mx parameter. The lookup fails open and adds a DNS query to the
// validation.
func (r Indisposable) InspectMXRecords() Indisposable {
	r.mx = true
	return r
}

// Message replaces DefaultMessage for a disposable address. The email rule's message for an
// invalid address is unchanged.
func (r Indisposable) Message(text string) Indisposable {
	r.message = text
	return r
}

// Validate implements validation.Rule, PHP's Indisposable::validate.
//
// A value over disposable.MaxEmailBytes is not an address: it fails with the email rule's
// message before the email rule reads it.
func (r Indisposable) Validate(ctx context.Context, field validation.Field) error {
	if field.Value != nil && reflect.ValueOf(field.Value).Kind() == reflect.String && reflect.ValueOf(field.Value).Len() > disposable.MaxEmailBytes {
		return &validation.Failure{Rule: "email"}
	}
	if err := rule.Email.Validate(ctx, field); err != nil {
		return err
	}
	// The same string the email rule read, also for a defined string type.
	email, ok := field.Value.(string)
	if !ok {
		email = reflect.ValueOf(field.Value).String()
	}
	var opts []disposable.CheckOption
	if r.mx {
		opts = append(opts, disposable.CheckMX())
	}
	if From(ctx).IsDisposable(ctx, email, opts...) {
		return &validation.Failure{Rule: "indisposable", Message: cmp.Or(r.message, DefaultMessage)}
	}
	return nil
}
