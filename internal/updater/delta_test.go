package updater

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/delta"
	"gorgeous-installer/internal/deltacache"
)

func isolateUpdateCache(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"LOCALAPPDATA", "HOME", "XDG_CACHE_HOME"} {
		t.Setenv(key, dir)
	}
}

func updateFixtureZIP(t *testing.T, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	file, err := w.Create("version.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte(version)); err != nil {
		t.Fatal(err)
	}
	shared, err := w.Create("shared.bin")
	if err != nil {
		t.Fatal(err)
	}
	block := make([]byte, 256<<10)
	r := rand.New(rand.NewPCG(123, 456))
	for i := range block {
		block[i] = byte(r.Uint32())
	}
	if _, err := shared.Write(block); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDeltaUpdateWithSignedDownloads(t *testing.T) {
	base := updateFixtureZIP(t, "previous")
	target := updateFixtureZIP(t, "new")
	tmp := t.TempDir()
	a, b, p := filepath.Join(tmp, "base.zip"), filepath.Join(tmp, "target.zip"), filepath.Join(tmp, "patch.gtd")
	if err := os.WriteFile(a, base, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, target, 0600); err != nil {
		t.Fatal(err)
	}
	if err := delta.Create(a, b, p); err != nil {
		t.Fatal(err)
	}
	patch, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(patch)*10 >= len(target) {
		t.Fatalf("unexpected patch size %d for %d", len(patch), len(target))
	}
	t.Logf("ZIP %d bytes, patch %d bytes", len(target), len(patch))
	digest := func(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }
	sign := func(url, sha string) string {
		msg := []byte("gorgeous-release-v1\n" + url + "\n2.0\n" + sha + "\n")
		return base64.StdEncoding.EncodeToString(ed25519.Sign(fixtureSigningKey(), msg))
	}
	t.Setenv("GORGEOUS_RELEASE_PUBLIC_KEY", base64.StdEncoding.EncodeToString(fixtureSigningKey().Public().(ed25519.PublicKey)))
	t.Setenv("GORGEOUS_ALLOW_NETWORK", "1")
	t.Setenv("GORGEOUS_OFFLINE", "")
	for _, tc := range []struct {
		name     string
		requests []string
		reject   bool
	}{
		{"cached", []string{"/patch"}, false},
		{"cold", []string{"/base", "/patch"}, false},
		{"no user cache", []string{"/base", "/patch"}, false},
		{"bad cache", []string{"/base", "/patch"}, false},
		{"bad patch", []string{"/patch"}, true},
		{"bad base", []string{"/base"}, true},
		{"bad patch signature", nil, true},
		{"bad base signature", nil, true},
		{"bad cached base signature", nil, true},
		{"bad patch size", []string{"/patch"}, true},
		{"wrong target size", []string{"/patch"}, true},
		{"invalid target signature", nil, true},
		{"wrong identity", nil, true},
		{"missing format", nil, true},
		{"unsupported format", nil, true},
		{"missing metadata", nil, true},
		{"stripped format and metadata", nil, true},
		{"insecure base URL", nil, true},
		{"redirected patch", []string{"/patch"}, true},
		{"upgrade required", nil, true},
		{"full", []string{"/full"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateUpdateCache(t)
			cache, err := deltacache.Path("updater", "source")
			if err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "no user cache":
				for _, key := range []string{"LOCALAPPDATA", "HOME", "XDG_CACHE_HOME"} {
					t.Setenv(key, "")
				}
				if _, err := deltacache.Path("updater", "source"); err == nil {
					t.Fatal("expected unavailable user cache")
				}
			case "cold", "bad base", "bad base signature", "full":
			default:
				if err := deltacache.Save(cache, a, digest(base)); err != nil {
					t.Fatal(err)
				}
				if tc.name == "bad cache" {
					if err := os.WriteFile(cache, []byte("corrupt"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			var mu sync.Mutex
			var got []string
			var server *httptest.Server
			server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/installer/update-check" {
					if r.Header.Get("X-Gorgeous-Delta") != "GTD1" || r.URL.Query().Get("type") != "source" {
						t.Error("missing GTD1 source capability")
					}
					if tc.name == "upgrade required" {
						w.WriteHeader(http.StatusNotAcceptable)
						return
					}
					u := server.URL
					d := &api.InstallerDelta{
						BaseSha256: digest(base), BaseUrl: u + "/base", BaseSignatureEd25519: sign(u+"/base", digest(base)),
						PatchSha256: digest(patch), PatchUrl: u + "/patch", SignatureEd25519: sign(u+"/patch", digest(patch)),
						TargetSize: int64(len(target)), PatchSize: int64(len(patch)),
					}
					format := api.DeltaFormat
					identity := u + "/releases/2/delta.json?signature=identity"
					if tc.name == "full" {
						identity = u + "/full"
					}
					sig := sign(identity, digest(target))
					token := identity
					switch tc.name {
					case "bad base signature", "bad cached base signature":
						d.BaseSignatureEd25519 = ""
					case "bad patch signature":
						d.SignatureEd25519 = ""
					case "bad patch size":
						d.PatchSize--
					case "wrong target size":
						d.TargetSize++
					case "invalid target signature":
						sig = ""
					case "wrong identity":
						token += "mismatch"
					case "missing format":
						format = ""
					case "unsupported format":
						format = "GTD2"
					case "missing metadata":
						d = nil
					case "insecure base URL":
						d.BaseUrl = "http://insecure.invalid/base"
						d.BaseSignatureEd25519 = sign(d.BaseUrl, d.BaseSha256)
					case "stripped format and metadata", "full":
						format = ""
						d = nil
					}
					if err := json.NewEncoder(w).Encode(api.InstallerUpdateResponse{Format: format, Delta: d, DownloadToken: token, DownloadUrl: identity, SignatureEd25519: sig, UpdateAvailable: true, LatestVersion: "2.0", ChecksumSha256: digest(target)}); err != nil {
						t.Error(err)
					}
					return
				}
				mu.Lock()
				got = append(got, r.URL.Path)
				mu.Unlock()
				switch r.URL.Path {
				case "/base":
					if tc.name == "bad base" {
						w.Write(target)
						return
					}
					w.Write(base)
				case "/patch":
					if tc.name == "redirected patch" {
						http.Redirect(w, r, "/full", http.StatusFound)
						return
					}
					if tc.name == "bad patch" {
						w.Write(make([]byte, len(patch)))
						return
					}
					w.Write(patch)
				case "/full":
					w.Write(target)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			oldURL, transport := api.BaseURL, http.DefaultTransport
			api.BaseURL, http.DefaultTransport = server.URL, server.Client().Transport
			defer func() { api.BaseURL, http.DefaultTransport = oldURL, transport }()
			dest := t.TempDir()
			err = PerformUpdate(dest, false)
			if (err != nil) != tc.reject {
				t.Fatalf("update err %v, reject %v", err, tc.reject)
			}
			if (tc.name == "upgrade required" || tc.name == "unsupported format") && !errors.Is(err, api.ErrInstallerUpgradeRequired) {
				t.Fatalf("expected upgrade error: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(tc.requests, got) {
				t.Fatalf("requests %v, want %v", got, tc.requests)
			}
			installed, readErr := os.ReadFile(filepath.Join(dest, "version.txt"))
			if tc.reject {
				if !os.IsNotExist(readErr) {
					t.Fatal("failed verification wrote to install path")
				}
				return
			}
			if readErr != nil || string(installed) != "new" {
				t.Fatalf("installed %q: %v", installed, readErr)
			}
			expected := digest(base)
			if tc.name == "full" {
				expected = digest(target)
			}
			if tc.name != "no user cache" {
				if err := deltacache.Verify(cache, expected); err != nil {
					t.Fatalf("retained anchor: %v", err)
				}
			}
		})
	}
}
