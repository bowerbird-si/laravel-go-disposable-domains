package disposable_test

import (
	"fmt"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// ExampleBundled reads the bundled list, the domains.json that
// propaganistas/laravel-disposable-email 3.0.1 ships.
func ExampleBundled() {
	domains := disposable.Bundled()
	fmt.Println(len(domains) == disposable.BundledEntries)
	fmt.Println(disposable.BundledSHA256)
	// Output:
	// true
	// 38e9f61b8e527629c6f9e2ca08d1192f6244d70a504078f3cbc2be986ec957ab
}

// ExampleParse decodes a domain list as DefaultFetcher::handle and getFromStorage do.
func ExampleParse() {
	domains, err := disposable.Parse([]byte(`["yopmail.com", "mailinator.com"]`))
	fmt.Println(domains, err)
	// Output:
	// [yopmail.com mailinator.com] <nil>
}
