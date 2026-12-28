// Package files contains private, atomic file operations for the CLI.
package files

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"gohand/internal/obj"
)

func ID(n int) string { b := make([]byte, n); rand.Read(b); return hex.EncodeToString(b) }
func UUID(id string) string {
	if len(id) != 32 {
		return id
	}
	return id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]
}

func UUIDHex() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return hex.EncodeToString(b[:])
}

func Write(path string, b []byte) error { return write(path, "", b, os.Rename) }

// WriteVersion associates the just-written bytes with the published file.
// A concurrent replacement or modification invalidates the cache key.
// If mirror is nonempty, publish an independent copy there second. A mirror
// failure still returns the published primary's version.
func WriteVersion(path, mirror string, b []byte) (Version, error) {
	var v Version
	err := write(path, mirror, b, func(tmp, dst string) error {
		before := FileVersion(tmp)
		if err := os.Rename(tmp, dst); err != nil {
			return err
		}
		after := FileVersion(dst)
		// Rename may update ctime, but not the file identity, mtime or size.
		before.changed = after.changed
		if before == after {
			v = after
		}
		return nil
	})
	return v, err
}

// WriteNew publishes a complete file only if no entry already has that name.
func WriteNew(path string, b []byte) error { return write(path, "", b, os.Link) }

func write(path, mirror string, b []byte, publish func(string, string) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		f.Close()
		return err
	}

	// Snapshot the private file, never the editable path after publication.
	var dst *os.File
	var cloned bool
	if mirror != "" {
		dst, cloned = prepareMirror(f, mirror)
	}
	if err = f.Close(); err == nil {
		err = publish(f.Name(), path)
	}
	if dst == nil {
		if err == nil && mirror != "" {
			return Write(mirror, b)
		}
		return err
	}
	defer os.Remove(dst.Name())
	if err == nil && !cloned {
		_, err = dst.WriteAt(b, 0)
	}
	if err == nil {
		err = dst.Sync()
	}
	closeErr := dst.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(dst.Name(), mirror)
}

func WriteJSON(path string, v any) error {
	b, err := obj.JSON(v, " ")
	if err != nil {
		return err
	}
	return Write(path, b)
}

func ReadJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s is not valid JSON (%w)", path, err)
	}
	return nil
}

func Object(path string) (obj.Object, error) {
	var data obj.Object
	err := ReadJSON(path, &data)
	if errors.Is(err, fs.ErrNotExist) {
		return obj.Object{}, nil
	}
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("%s must hold a JSON object ({...})", path)
	}
	return data, nil
}

func Text(path string) string { b, _ := os.ReadFile(path); return string(b) }
func Exists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

var ErrBusy = errors.New("another process is running this session")

// Lock returns a file whose Close releases the advisory lock. Never unlink
// a lock file: another writer might already be waiting on its inode.
func Lock(path string, wait bool) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	mode := syscall.LOCK_EX
	if !wait {
		mode |= syscall.LOCK_NB
	}
	if err = syscall.Flock(int(f.Fd()), mode); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return f, nil
}

func Update(path string, edit func(obj.Object) error) error {
	lock, err := Lock(path+".lock", true)
	if err != nil {
		return err
	}
	defer lock.Close()
	data, err := Object(path)
	if err != nil {
		return err
	}
	if err = edit(data); err != nil {
		return err
	}
	return WriteJSON(path, data)
}
