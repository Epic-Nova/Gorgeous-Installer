package publishing

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	aeszip "github.com/yeka/zip"
)

// archiveEntry keeps only metadata in memory, even for multi-gigabyte cooked assets.
type archiveEntry struct {
	name, link string
	size       int64
	mode       int64
	sum        [sha256.Size]byte
}

type archiveInput struct {
	ctx context.Context
	r   io.Reader
}

func (in archiveInput) Read(p []byte) (int, error) {
	if err := in.ctx.Err(); err != nil {
		return 0, err
	}
	return in.r.Read(p)
}

// Publish only after all writers have flushed, closed and passed verification.
// Keeping the temporary file beside the destination allows a single rename.
func replaceArtifact(dst string, write func(*os.File) error, check func(string) error) error {
	f, err := os.CreateTemp(filepath.Dir(dst), ".publish-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if check != nil {
		if err = check(f.Name()); err != nil {
			return err
		}
	}
	return os.Rename(f.Name(), dst)
}

// WriteChecksum writes a SHA-256 sidecar for a finished local artifact.
func WriteChecksum(path string) error { return checksum(path) }

func checksum(path string) error {
	if strings.ContainsAny(filepath.Base(path), "\r\n") {
		return errors.New("invalid checksum filename")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	digest := sha256.New()
	_, err = io.Copy(digest, file)
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return replaceArtifact(path+".sha256", func(f *os.File) error {
		_, err := fmt.Fprintf(f, "%x  %s\n", digest.Sum(nil), filepath.Base(path))
		return err
	}, nil)
}

func makeArchive(ctx context.Context, sourceDir, rootName, destFile, password string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if sourceDir == "" || !filepath.IsLocal(rootName) || strings.ContainsAny(rootName, "/\\:\r\n\x00") ||
		strings.TrimRight(rootName, ". ") != rootName {
		return fmt.Errorf("invalid archive source or root %q", rootName)
	}
	lower := strings.ToLower(destFile)
	linux := strings.HasSuffix(lower, ".tar.gz")
	if !linux && !strings.HasSuffix(lower, ".zip") {
		return fmt.Errorf("unsupported archive %q", destFile)
	}
	if linux && password != "" {
		return errors.New("password protection requires a ZIP archive")
	}
	src, err := filepath.Abs(sourceDir)
	if err != nil {
		return err
	}
	if src, err = filepath.EvalSymlinks(src); err != nil {
		return err
	}
	root, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := os.MkdirAll(filepath.Dir(destFile), 0755); err != nil {
		return err
	}
	parent, err := filepath.Abs(filepath.Dir(destFile))
	if err != nil {
		return err
	}
	if parent, err = filepath.EvalSymlinks(parent); err != nil {
		return err
	}
	if rel, err := filepath.Rel(src, parent); err == nil && filepath.IsLocal(rel) {
		return errors.New("archive destination must be outside its source directory")
	}

	var entries []archiveEntry
	write := func(out *os.File) (err error) {
		var tw *tar.Writer
		var zw *zip.Writer
		var encrypted *aeszip.Writer
		switch {
		case linux:
			gz := gzip.NewWriter(out)
			tw = tar.NewWriter(gz)
			defer func() { err = errors.Join(err, tw.Close(), gz.Close()) }()
		case password != "":
			encrypted = aeszip.NewWriter(out)
			defer func() { err = errors.Join(err, encrypted.Close()) }()
		default:
			zw = zip.NewWriter(out)
			defer func() { err = errors.Join(err, zw.Close()) }()
		}

		return fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\r\n") {
				return fmt.Errorf("unsafe member %q", name)
			}
			e := archiveEntry{name: rootName + "/" + name, mode: 0644}
			local := filepath.FromSlash(name)
			if d.Type()&os.ModeSymlink != 0 {
				// Canonicalize internal aliases such as libFoo.so -> libFoo.so.1.
				// Never walk linked directories or store an absolute target.
				actual, err := filepath.EvalSymlinks(filepath.Join(src, local))
				if err != nil {
					return err
				}
				target, err := filepath.Rel(src, actual)
				if err != nil || !filepath.IsLocal(target) {
					return fmt.Errorf("link escapes source: %q", name)
				}
				info, err := root.Stat(target)
				if err != nil {
					return err
				}
				if !info.Mode().IsRegular() {
					return nil
				}
				if linux {
					link, err := filepath.Rel(filepath.Dir(local), target)
					if err != nil {
						return err
					}
					e.link, e.mode = filepath.ToSlash(link), 0777
					if err := tw.WriteHeader(&tar.Header{Name: e.name, Linkname: e.link, Mode: e.mode, Typeflag: tar.TypeSymlink}); err != nil {
						return err
					}
					entries = append(entries, e)
					return nil
				}
				// Windows ZIP extractors cannot reliably recreate symlinks.
				local = target
			} else if !d.Type().IsRegular() {
				return fmt.Errorf("unsupported file type for %q", name)
			}

			f, err := root.Open(local)
			if err != nil {
				return err
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("not a regular file: %q", name)
			}
			e.size = info.Size()
			var dst io.Writer
			var script bool
			switch {
			case linux:
				var prefix [8]byte
				n, err := f.ReadAt(prefix[:], 0)
				if err != nil && err != io.EOF {
					return err
				}
				elf := bytes.HasPrefix(prefix[:n], []byte("\x7fELF"))
				script = !elf && (bytes.HasPrefix(bytes.TrimPrefix(prefix[:n], []byte("\xef\xbb\xbf")), []byte("#!")) ||
					strings.EqualFold(filepath.Ext(name), ".sh") || strings.EqualFold(filepath.Ext(name), ".bash"))
				if elf || script || info.Mode().Perm()&0111 != 0 {
					e.mode = 0755
				}
				// tar headers require the converted length before the first byte.
				if script {
					e.size, err = copyScript(io.Discard, archiveInput{ctx, f})
					if err != nil {
						return err
					}
					if _, err = f.Seek(0, io.SeekStart); err != nil {
						return err
					}
				}
				err = tw.WriteHeader(&tar.Header{Name: e.name, Mode: e.mode, Size: e.size, ModTime: info.ModTime(), Typeflag: tar.TypeReg})
				dst = tw
			case encrypted != nil:
				h, headerErr := aeszip.FileInfoHeader(info)
				if headerErr != nil {
					return headerErr
				}
				h.Name, h.Method = e.name, aeszip.Deflate
				h.Flags |= 1 << 11 // UTF-8 filenames
				h.SetPassword(password)
				h.SetEncryptionMethod(aeszip.AES256Encryption)
				dst, err = encrypted.CreateHeader(h)
			default:
				h, headerErr := zip.FileInfoHeader(info)
				if headerErr != nil {
					return headerErr
				}
				h.Name, h.Method = e.name, zip.Deflate
				dst, err = zw.CreateHeader(h)
			}
			if err != nil {
				return err
			}
			digest := sha256.New()
			dst = io.MultiWriter(dst, digest)
			copyData := io.Copy
			if script {
				copyData = copyScript
			}
			n, err := copyData(dst, archiveInput{ctx, f})
			if err != nil {
				return fmt.Errorf("write %s: %w", e.name, err)
			}
			if n != e.size {
				return fmt.Errorf("source size changed while archiving %s", name)
			}
			copy(e.sum[:], digest.Sum(nil))
			entries = append(entries, e)
			return nil
		})
	}

	return replaceArtifact(destFile, write, func(file string) error {
		if len(entries) == 0 {
			return errors.New("refusing to publish an empty archive")
		}
		if err := verifyArchive(ctx, file, password, linux, entries); err != nil {
			return fmt.Errorf("verify %s: %w", filepath.Base(destFile), err)
		}
		return ctx.Err()
	})
}

// Convert CRLF and remove a UTF-8 BOM from shell scripts without retaining whole
// files or assuming that the two line-ending bytes arrive in the same read.
func copyScript(w io.Writer, r io.Reader) (int64, error) {
	buf := make([]byte, 65536)
	pending := 0
	var total int64
	first := true
	for {
		n, err := io.ReadFull(r, buf[pending:])
		end := n + pending
		pending = 0
		if err == nil && buf[end-1] == '\r' {
			end--
			pending = 1
		}
		block := buf[:end]
		if first {
			block = bytes.TrimPrefix(block, []byte("\xef\xbb\xbf"))
			first = false
		}
		block = bytes.ReplaceAll(block, []byte("\r\n"), []byte("\n"))
		written, writeErr := w.Write(block)
		total += int64(written)
		if writeErr != nil {
			return total, writeErr
		}
		if written != len(block) {
			return total, io.ErrShortWrite
		}
		if pending != 0 {
			buf[0] = '\r'
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

// Reopen the finished file independently, read every member and compare the
// uncompressed bytes with the stream sent to the writer, including zero files.
func verifyArchive(ctx context.Context, file, password string, linux bool, entries []archiveEntry) error {
	verify := func(e archiveEntry, name string, r io.Reader) error {
		if e.name != name {
			return fmt.Errorf("expected %q, got %q", e.name, name)
		}
		digest := sha256.New()
		n, err := io.Copy(digest, archiveInput{ctx, r})
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		if n != e.size || !bytes.Equal(e.sum[:], digest.Sum(nil)) {
			return fmt.Errorf("content mismatch in %s", name)
		}
		return ctx.Err()
	}
	if linux {
		f, err := os.Open(file)
		if err != nil {
			return err
		}
		defer f.Close()
		gz, err := gzip.NewReader(archiveInput{ctx, f})
		if err != nil {
			return err
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for _, e := range entries {
			h, err := tr.Next()
			if err != nil {
				return err
			}
			if h.Name != e.name || h.Size != e.size || h.Mode != e.mode {
				return fmt.Errorf("tar metadata mismatch in %s", e.name)
			}
			if e.link != "" {
				if h.Typeflag != tar.TypeSymlink || h.Linkname != e.link {
					return fmt.Errorf("invalid link %q", e.name)
				}
				continue
			}
			if h.Typeflag != tar.TypeReg {
				return fmt.Errorf("invalid file type in %s", e.name)
			}
			if err := verify(e, h.Name, tr); err != nil {
				return err
			}
		}
		if _, err = tr.Next(); err != io.EOF {
			return errors.New("unexpected data at end of tar")
		}
		// Consume the gzip footer to verify its CRC too.
		n, err := io.Copy(io.Discard, gz)
		if err != nil {
			return err
		}
		if n != 0 {
			return errors.New("unexpected data after tar")
		}
		return nil
	}

	var count int
	var open func(int) (string, io.ReadCloser, error)
	if password != "" {
		z, err := aeszip.OpenReader(file)
		if err != nil {
			return err
		}
		defer z.Close()
		count = len(z.File)
		open = func(i int) (string, io.ReadCloser, error) {
			f := z.File[i]
			if !f.IsEncrypted() {
				return f.Name, nil, fmt.Errorf("unencrypted entry %s", f.Name)
			}
			f.SetPassword(password)
			// Bound memory while verifying large assets. The output is only
			// hashed here, never extracted or published before validation.
			f.DeferAuth = true
			r, err := f.Open()
			return f.Name, r, err
		}
	} else {
		z, err := zip.OpenReader(file)
		if err != nil {
			return err
		}
		defer z.Close()
		count = len(z.File)
		open = func(i int) (string, io.ReadCloser, error) {
			f := z.File[i]
			r, err := f.Open()
			return f.Name, r, err
		}
	}
	if count != len(entries) {
		return fmt.Errorf("expected %d ZIP members, got %d", len(entries), count)
	}
	for i, e := range entries {
		name, r, err := open(i)
		if err != nil {
			return err
		}
		if err = errors.Join(verify(e, name, r), r.Close()); err != nil {
			return err
		}
	}
	return nil
}
