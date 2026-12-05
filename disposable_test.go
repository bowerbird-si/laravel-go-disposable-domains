package disposable

import "testing"

func TestVersion(t *testing.T) {
	if Version == "0.0.0" || Version == "" {
		t.Fatal("Version is not set")
	}
}
