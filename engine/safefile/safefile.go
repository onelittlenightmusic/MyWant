// Package safefile writes a file whole or not at all: into a file of its
// own beside it, renamed over it when complete. A reader never sees half of
// one, and a write stopped halfway (a crash, the disk full) leaves the file
// as it was. Every file the server keeps goes through it — they were written
// 28 ways, some straight over the file (a crash mid-write left it empty or
// cut), some through a fixed name.tmp two writers could share.
package safefile

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
)

// Write writes data to path, whole or not at all, with perm.
func Write(path string, data []byte, perm os.FileMode) error {
	return WriteFunc(path, perm, func(w io.Writer) error {
		_, err := io.Copy(w, bytes.NewReader(data))
		return err
	})
}

// WriteFunc writes to path what fill writes, whole or not at all, with
// perm. When fill fails, the file is left as it was.
func WriteFunc(path string, perm os.FileMode, fill func(io.Writer) error) error {
	// A link is followed: the file it names is the one replaced, as writing
	// straight to the link did.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	fail := func(err error) error {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := fill(tmp); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(perm); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
