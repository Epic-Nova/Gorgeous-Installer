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
	"os"
	"path/filepath"
	"testing"

	aeszip "github.com/yeka/zip"
)

func archiveFixture(t *testing.T, dir, name string, b []byte) string {
	t.Helper()
	dst := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0644); err != nil {
		t.Fatal(err)
	}
	return dst
}

func readArtifact(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestPublisherZip(t *testing.T) {
	for _, password := range []string{"", "cobalt"} {
		t.Run(fmt.Sprintf("encrypted=%t", password != ""), func(t *testing.T) {
			tmp := t.TempDir()
			source := filepath.Join(tmp, "source")
			files := map[string][]byte{
				"GorgeousLoadingScreens.uplugin": []byte("{}\r\n"),
				"Intermediate/Build/Linux/obj.o": bytes.Repeat([]byte{22, 33, 1, 77}, 200000),
				"Binaries/Win64/Symbols.pdb":     []byte("symbols"),
				"Binaries/Win64/empty":           {},
				"Content/Äther/Signal.uasset":    []byte("content"),
			}
			for name, b := range files {
				archiveFixture(t, source, name, b)
			}
			out := archiveFixture(t, tmp, "Manual install.zip", []byte("old"))
			if err := makeArchive(context.Background(), source, "Plugin", out, password); err != nil {
				t.Fatal(err)
			}
			plain, err := zip.OpenReader(out)
			if err != nil {
				t.Fatal(err)
			}
			if len(plain.File) != len(files) {
				t.Fatalf("expected %d files, got %d", len(files), len(plain.File))
			}
			for _, f := range plain.File {
				if password != "" {
					if f.Method != 99 || f.Flags&1 == 0 || !bytes.Contains(f.Extra, []byte{1, 153, 7, 0, 2, 0, 'A', 'E', 3}) {
						t.Fatalf("expected AES-256 metadata on %q", f.Name)
					}
					continue
				}
				r, err := f.Open()
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(r)
				if err = errors.Join(err, r.Close()); err != nil {
					t.Fatal(err)
				}
				checkZipOutput(t, f.Name, body, files)
			}
			plain.Close()
			if password != "" {
				for _, pw := range []string{"incorrect", password} {
					archive, err := aeszip.OpenReader(out)
					if err != nil {
						t.Fatal(err)
					}
					for _, f := range archive.File {
						f.SetPassword(pw)
						r, err := f.Open()
						var body []byte
						if err == nil {
							body, err = io.ReadAll(r)
							err = errors.Join(err, r.Close())
						}
						if pw != password {
							if err == nil {
								t.Fatalf("accepted incorrect password for %s", f.Name)
							}
							continue
						}
						if err != nil {
							t.Fatal(err)
						}
						checkZipOutput(t, f.Name, body, files)
					}
					archive.Close()
				}
			}
			if len(files) != 0 {
				t.Fatal("missing files", files)
			}
			if err := checksum(out); err != nil {
				t.Fatal(err)
			}
			want := fmt.Sprintf("%x  Manual install.zip\n", sha256.Sum256(readArtifact(t, out)))
			if got := string(readArtifact(t, out+".sha256")); got != want {
				t.Fatalf("checksum %q want %q", got, want)
			}
		})
	}
}

func checkZipOutput(t *testing.T, name string, body []byte, expected map[string][]byte) {
	t.Helper()
	for path, b := range expected {
		if name == "Plugin/"+path {
			if !bytes.Equal(b, body) {
				t.Fatalf("wrong bytes for %s", name)
			}
			delete(expected, path)
			return
		}
	}
	t.Fatal("unexpected zip entry", name)
}

func TestPublisherLinux(t *testing.T) {
	tmp := t.TempDir()
	source := filepath.Join(tmp, "stage")
	script := append(bytes.Repeat([]byte("X"), 65535), []byte("\r\nrun\r\n")...)
	files := map[string][]byte{
		"Bin/Relay":          []byte("\x7fELF\x00\r\n"),
		"Bin/Relay.sh":       script,
		"Launch":             []byte("\xef\xbb\xbf#!/bin/sh\r\nexec ./Bin/Relay\r\n"),
		"Content/config.txt": []byte("keep\r\n"),
		"Content/empty":      {},
	}
	for name, b := range files {
		archiveFixture(t, source, name, b)
	}
	out := filepath.Join(tmp, "out", "Linux.tar.gz")
	if err := makeArchive(context.Background(), source, "Linux", out, ""); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(readArtifact(t, out)))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		name := h.Name
		if len(name) <= 6 || name[:6] != "Linux/" {
			t.Fatalf("unrooted name %s", name)
		}
		name = name[6:]
		want, ok := files[name]
		if !ok {
			t.Fatalf("unexpected member %s", name)
		}
		var mode int64 = 0644
		if name == "Launch" || name == "Bin/Relay.sh" {
			want = bytes.ReplaceAll(bytes.TrimPrefix(want, []byte("\xef\xbb\xbf")), []byte("\r\n"), []byte("\n"))
			mode = 0755
		}
		if name == "Bin/Relay" {
			mode = 0755
		}
		got, err := io.ReadAll(tr)
		if err != nil || !bytes.Equal(got, want) || h.Mode != mode {
			t.Fatalf("invalid member %s mode %o size %d err %v", h.Name, h.Mode, len(got), err)
		}
		delete(files, name)
	}
	if len(files) != 0 {
		t.Fatal("missing entries", files)
	}
}

func TestPublisherRejectsUnsafeTargets(t *testing.T) {
	tmp := t.TempDir()
	source := filepath.Join(tmp, "source")
	archiveFixture(t, source, "demo.txt", []byte("ready"))
	out := archiveFixture(t, tmp, "old.zip", []byte("safe"))
	for _, name := range []string{"", ".", "..", "../escape", "folder/name", "a\\b", "D:escape"} {
		if err := makeArchive(context.Background(), source, name, out, ""); err == nil {
			t.Fatal("accepted invalid root", name)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := makeArchive(ctx, source, "safe", out, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := makeArchive(context.Background(), source, "safe", filepath.Join(source, "nested.zip"), ""); err == nil {
		t.Fatal("nested destination accepted")
	}
	if err := makeArchive(context.Background(), source, "safe", out+".tar.gz", "secret"); err == nil {
		t.Fatal("plaintext tar with password accepted")
	}
	sentinel := errors.New("verification failed")
	err := replaceArtifact(out, func(f *os.File) error { _, err := f.WriteString("unverified"); return err }, func(string) error { return sentinel })
	if !errors.Is(err, sentinel) || string(readArtifact(t, out)) != "safe" {
		t.Fatal("failed update replaced existing artifact")
	}
	if files, _ := filepath.Glob(filepath.Join(tmp, ".publish-*")); len(files) != 0 {
		t.Fatalf("temporary files left behind %v", files)
	}
}

func TestPublisherSymlinks(t *testing.T) {
	tmp := t.TempDir()
	source := filepath.Join(tmp, "source")
	archiveFixture(t, source, "lib.so.1", []byte("ELF library"))
	if err := os.Symlink("lib.so.1", filepath.Join(source, "lib.so")); err != nil {
		t.Skip("symlink creation unavailable", err)
	}
	out := filepath.Join(tmp, "linux.tar.gz")
	if err := makeArchive(context.Background(), source, "Game", out, ""); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(readArtifact(t, out)))
	if err != nil {
		t.Fatal(err)
	}
	h, err := tar.NewReader(gz).Next()
	if err != nil || h.Typeflag != tar.TypeSymlink || h.Linkname != "lib.so.1" || h.Name != "Game/lib.so" {
		t.Fatalf("missing library alias: %#v %v", h, err)
	}
	gz.Close()
	outside := archiveFixture(t, tmp, "outside.txt", []byte("private"))
	if err := os.Symlink(outside, filepath.Join(source, "bad")); err != nil {
		t.Fatal(err)
	}
	before := readArtifact(t, out)
	if err := makeArchive(context.Background(), source, "Game", out, ""); err == nil {
		t.Fatal("accepted outside symlink")
	}
	if !bytes.Equal(before, readArtifact(t, out)) {
		t.Fatal("replaced existing archive on error")
	}
}
