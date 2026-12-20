// Package deltacache retains a single verified full ZIP per update channel.
// Publishers and consumers use different scopes, even on the same machine.
package deltacache

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gorgeous-installer/internal/delta"
)

// Path uses a digest so an identifier can never introduce a directory component.
func Path(scope, id string) (string, error) {
	root, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	key := sha256.Sum256([]byte(scope + "\x00" + id))
	return filepath.Join(root, "GorgeousInstaller", "deltas", fmt.Sprintf("%x.zip", key)), nil
}

func verifyCopy(dst io.Writer, path, expectedSHA string) error {
	expected, err := hex.DecodeString(expectedSHA)
	if err != nil || len(expected) != sha256.Size {
		return errors.New("invalid base ZIP checksum")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > delta.MaxFileSize {
		return errors.New("invalid base ZIP file or size")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if actual, err := f.Stat(); err != nil || !os.SameFile(info, actual) {
		return errors.New("base ZIP changed before verification")
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(f, info.Size()+1))
	if err != nil {
		return err
	}
	if n != info.Size() || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), expectedSHA) {
		return errors.New("base ZIP checksum mismatch")
	}
	return nil
}

// Verify checks the cached bytes against the exact advertised full version.
func Verify(path, expectedSHA string) error {
	return verifyCopy(io.Discard, path, expectedSHA)
}

// Save replaces a cache entry only after a successful hash-checked copy.
func Save(path, source, expectedSHA string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return errors.New("invalid ZIP cache directory")
	}
	temp, err := os.CreateTemp(dir, ".base-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	err = verifyCopy(temp, source, expectedSHA)
	closeErr := temp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(temp.Name(), path)
}
