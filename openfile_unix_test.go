//go:build unix

package disposable

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fifo creates a FIFO and a symbolic link to it.
func fifo(t *testing.T) (path, link string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Skipf("cannot create a FIFO: %v", err)
	}
	link = path + "-link"
	if err := os.Symlink(path, link); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}
	return path, link
}

// within runs fn and fails the test when it has not returned after a while: a blocking open
// shows as that, not as a hang.
func within(t *testing.T, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		fn()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the call did not return: it blocked on a special file")
	}
}

// A FIFO at the storage path, or behind a symbolic link to one, is reported and the bundled
// list is used. Opening it does not wait for a writer, and it is left in place.
func TestFIFOAsStorageIsReportedWithoutBlocking(t *testing.T) {
	path, link := fifo(t)
	ctx := context.Background()
	for _, candidate := range []string{path, link} {
		d, err := New(WithStoragePath(candidate), WithRefreshInterval(0))
		if err != nil {
			t.Fatal(err)
		}
		var loadErr error
		within(t, func() { loadErr = d.Bootstrap(ctx) })
		if !errors.Is(loadErr, errNotAFile) || !strings.Contains(loadErr.Error(), "FIFO") {
			t.Errorf("Bootstrap over %s = %v, want an error naming a FIFO", candidate, loadErr)
		}
		if !d.IsDisposable(ctx, "x@yopmail.com") {
			t.Error("the bundled list is not in use")
		}
		within(t, func() { loadErr = d.FlushStorage() })
		if loadErr != nil {
			t.Errorf("FlushStorage = %v, want nil", loadErr)
		}
		if _, err := os.Stat(candidate); err != nil {
			t.Errorf("FlushStorage removed the FIFO: %v", err)
		}
	}
}

// A FIFO as a source, or behind a symbolic link to one, is refused without waiting for a writer.
func TestFIFOAsSourceIsRefusedWithoutBlocking(t *testing.T) {
	path, link := fifo(t)
	fetcher, err := NewDefaultFetcher()
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []string{path, link} {
		var (
			data []byte
			err  error
		)
		within(t, func() { data, err = fetcher.Fetch(context.Background(), candidate) })
		if data != nil || !errors.Is(err, ErrFetch) || !strings.Contains(err.Error(), "not a regular file") {
			t.Errorf("Fetch(%s) = %s, %v; want ErrFetch naming a file that is not regular", candidate, data, err)
		}
	}
}
