//go:build unix

package disposable

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// openRegular opens path for reading and returns it only when it is a regular file. The file is
// opened without blocking, so a FIFO at the path, or behind a symbolic link to it, does not
// hold the caller until a writer comes. A directory reads as absent, as PHP's is_file check
// does; any other file type is an error.
func openRegular(path string) (*os.File, fs.FileInfo, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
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
