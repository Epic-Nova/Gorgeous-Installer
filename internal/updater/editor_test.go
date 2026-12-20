package updater

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/delta"
	"gorgeous-installer/internal/deltacache"
)

func TestEditorPatchRelease(t *testing.T) {
	t.Setenv("GORGEOUS_OFFLINE", "")
	t.Setenv("GORGEOUS_ALLOW_NETWORK", "1")
	key := fixtureSigningKey()
	t.Setenv("GORGEOUS_RELEASE_PUBLIC_KEY", base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)))
	digest := func(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
	sign := func(id, sha string) string {
		signed := "gorgeous-release-v1\n" + id + "\n2.0\n" + sha + "\n"
		return base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(signed)))
	}
	base, target := updateFixtureZIP(t, "base"), updateFixtureZIP(t, "edited")
	dir := t.TempDir()
	a, b, p := filepath.Join(dir, "base.zip"), filepath.Join(dir, "target.zip"), filepath.Join(dir, "patch.gtd")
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
	const token = "EditorToken"
	const resolve = "/api/v1/downloads/" + token
	for _, tc := range []struct {
		name     string
		requests []string
		want     error
	}{
		{"cached", []string{resolve, "/patch"}, nil},
		{"cold", []string{resolve, "/base", "/patch"}, nil},
		{"catalog", []string{"/delta.json", "/patch"}, nil},
		{"wrong version", []string{resolve}, ErrEditorMetadata},
		{"wrong checksum", []string{resolve}, ErrEditorMetadata},
		{"invalid patch signature", []string{resolve}, ErrEditorMetadata},
		{"oversized manifest", []string{resolve}, ErrEditorMetadata},
		{"bad patch", []string{resolve, "/patch"}, errors.New("download failure")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateUpdateCache(t)
			cache, err := deltacache.Path("editor", "GorgeousCore")
			if err != nil {
				t.Fatal(err)
			}
			if tc.name != "cold" {
				if err := deltacache.Save(cache, a, digest(base)); err != nil {
					t.Fatal(err)
				}
			}
			var requests []string
			var mu sync.Mutex
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				requests = append(requests, r.URL.Path)
				mu.Unlock()
				switch r.URL.Path {
				case resolve, "/delta.json":
					if r.Header.Get("X-Gorgeous-Delta") != api.DeltaFormat {
						t.Error("missing GTD1 header")
					}
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
					u := "https://" + r.Host
					d := api.InstallerDelta{
						BaseSha256: digest(base), BaseUrl: u + "/base", BaseSignatureEd25519: sign(u+"/base", digest(base)),
						PatchSha256: digest(patch), PatchUrl: u + "/patch", SignatureEd25519: sign(u+"/patch", digest(patch)),
						TargetSize: int64(len(target)), PatchSize: int64(len(patch)),
					}
					manifest := map[string]any{"Format": api.DeltaFormat, "Version": "2.0", "ChecksumSha256": digest(target), "Delta": &d}
					switch tc.name {
					case "wrong version":
						manifest["Version"] = "1.0"
					case "wrong checksum":
						manifest["ChecksumSha256"] = digest(base)
					case "invalid patch signature":
						d.SignatureEd25519 = ""
					case "oversized manifest":
						manifest["Extra"] = strings.Repeat("X", editorMetadataLimit)
					}
					json.NewEncoder(w).Encode(manifest)
				case "/base":
					w.Write(base)
				case "/patch":
					if tc.name == "bad patch" {
						w.Write(make([]byte, len(patch)))
					} else {
						w.Write(patch)
					}
				default:
					t.Error("unexpected fallback")
				}
			}))
			defer server.Close()
			old := http.DefaultTransport
			http.DefaultTransport = server.Client().Transport
			defer func() { http.DefaultTransport = old }()
			release := api.InstallerUpdateResponse{DownloadToken: token, DownloadUrl: server.URL + resolve, LatestVersion: "2.0", ChecksumSha256: digest(target)}
			if tc.name == "catalog" {
				release.DownloadUrl = server.URL + "/delta.json?access=private"
				release.DownloadToken = release.DownloadUrl
			}
			release.SignatureEd25519 = sign(release.DownloadToken, release.ChecksumSha256)
			data, err := json.Marshal(release)
			if err != nil {
				t.Fatal(err)
			}
			outDir := t.TempDir()
			output := filepath.Join(outDir, "payload.zip")
			var progress bytes.Buffer
			err = PrepareEditorUpdate(bytes.NewReader(data), &progress, output, "GorgeousCore", server.URL)
			if (err == nil) != (tc.want == nil) || errors.Is(err, ErrEditorMetadata) != (tc.want == ErrEditorMetadata) {
				t.Fatalf("unexpected result: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(requests, tc.requests) {
				t.Fatalf("requests %v, want %v", requests, tc.requests)
			}
			files, err := os.ReadDir(outDir)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want != nil {
				if len(files) != 0 || strings.Contains(progress.String(), "READY") {
					t.Fatal("failed update left output")
				}
				return
			}
			if len(files) != 1 || progress.String() != "FETCH\nPATCH\nVERIFY\nREADY\n" {
				t.Fatal("unexpected output or progress")
			}
			content, err := os.ReadFile(output)
			if err != nil || !bytes.Equal(content, target) {
				t.Fatal("wrong reconstructed ZIP")
			}
			if deltacache.Verify(cache, digest(base)) != nil {
				t.Fatal("missing or replaced editor anchor")
			}
		})
	}
}

func TestEditorBoundaries(t *testing.T) {
	for _, origin := range []string{"", "http://example.test", "https://user@example.test", "https://example.test/path", "https://example.test?host=another", "https://example.test#fragment", "https://example.test:99000"} {
		if validEditorOrigin(origin) {
			t.Error("accepted invalid editor origin")
		}
	}
	dir := t.TempDir()
	out, other := filepath.Join(dir, "payload.zip"), filepath.Join(dir, "other.zip")
	for _, path := range []string{"payload.zip", other, filepath.Join(dir, "missing", "payload.zip")} {
		if _, err := editorOutputDir(path); !errors.Is(err, ErrEditorArguments) {
			t.Error("accepted invalid editor path")
		}
	}
	if err := os.WriteFile(out, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := editorOutputDir(out); !errors.Is(err, ErrEditorArguments) {
		t.Fatal("accepted nonempty staging directory")
	}
	if err := os.WriteFile(other, []byte("unexpected"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishEditorPayload(other, out, ""); err == nil {
		t.Fatal("replaced existing destination")
	}
	if got, err := os.ReadFile(out); err != nil || string(got) != "existing" {
		t.Fatal("damaged existing output")
	}
}
