package disposabledomains_test

import (
	"fmt"

	"github.com/bowerbird-si/laravel-go-disposable-domains"
)

// The quick start: the README shows this example, and CI runs it.
func Example() {
	fmt.Println(disposabledomains.Version != "")
	// Output: true
}
