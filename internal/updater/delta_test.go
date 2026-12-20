package updater

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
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
		{"bad cache", []string{"/base", "/patch"}, false},
		{"bad patch", []string{"/patch", "/full"}, false},
		{"bad base", []string{"/base", "/full"}, false},
		{"bad patch signature", []string{"/full"}, false},
		{"bad base signature", []string{"/full"}, false},
		{"bad patch size", []string{"/patch", "/full"}, false},
		{"wrong target size", []string{"/patch", "/full"}, false},
		{"invalid full signature", nil, true},
		{"broken fallback", []string{"/patch", "/full"}, true},
		{"legacy", []string{"/full"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateUpdateCache(t)
			cache, err := deltacache.Path("updater", "source")
			if err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "cold", "bad base", "bad base signature", "legacy":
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
					u := server.URL
					d := &api.InstallerDelta{
						BaseSha256: digest(base), BaseUrl: u + "/base", BaseSignatureEd25519: sign(u+"/base", digest(base)),
						PatchSha256: digest(patch), PatchUrl: u + "/patch", SignatureEd25519: sign(u+"/patch", digest(patch)),
						TargetSize: int64(len(target)), PatchSize: int64(len(patch)),
					}
					sig := sign(u+"/full", digest(target))
					switch tc.name {
					case "bad base signature":
						d.BaseSignatureEd25519 = ""
					case "bad patch signature":
						d.SignatureEd25519 = ""
					case "bad patch size":
						d.PatchSize--
					case "wrong target size":
						d.TargetSize++
					case "invalid full signature":
						sig = ""
					case "legacy":
						d = nil
					}
					if err := json.NewEncoder(w).Encode(api.InstallerUpdateResponse{Delta: d, DownloadToken: u + "/full", DownloadUrl: u + "/full", SignatureEd25519: sig, UpdateAvailable: true, LatestVersion: "2.0", ChecksumSha256: digest(target)}); err != nil {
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
					if tc.name == "bad patch" || tc.name == "broken fallback" {
						w.Write(make([]byte, len(patch)))
						return
					}
					w.Write(patch)
				case "/full":
					if tc.name == "broken fallback" {
						w.Write(base)
						return
					}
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
			if tc.name == "legacy" {
				expected = digest(target)
			}
			if tc.name != "bad base" && tc.name != "bad base signature" {
				if err := deltacache.Verify(cache, expected); err != nil {
					t.Fatalf("retained anchor: %v", err)
				}
			}
		})
	}
}
