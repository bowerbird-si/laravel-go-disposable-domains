//go:build !unix

package disposable

import (
	"fmt"
	"io/fs"
	"os"
)

// openRegular opens path for reading and returns it only when it is a regular file. A directory
// reads as absent, as PHP's is_file check does; any other file type is an error. Opening can
// block on a special file here: this platform has no non-blocking open in the os package.
func openRegular(path string) (*os.File, fs.FileInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, err
	}
	if info.Mode().IsRegular() {
		return file, info, nil
	}
	file.Close()
	if info.IsDir() {
		return nil, nil, fmt.Errorf("%w: %s is a directory", errAbsent, path)
	}
	return nil, nil, fmt.Errorf("%w: %s is a %s, not a regular file", errNotAFile, path, fileKind(info.Mode()))
}

func fileKind(mode fs.FileMode) string {
	switch mode.Type() {
	case fs.ModeDir:
		return "directory"
	case fs.ModeSymlink:
		return "symbolic link"
	case fs.ModeNamedPipe:
		return "FIFO"
	case fs.ModeSocket:
		return "socket"
	case fs.ModeDevice:
		return "device"
	}
	return "file of another type"
}
