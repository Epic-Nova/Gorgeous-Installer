package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/deltacache"
)

func TestPrepareUpdateCommand(t *testing.T) {
	var payload bytes.Buffer
	w := zip.NewWriter(&payload)
	entry, err := w.Create("config.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(payload.Bytes()))
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))
	t.Setenv("GORGEOUS_RELEASE_PUBLIC_KEY", base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)))
	t.Setenv("GORGEOUS_ALLOW_NETWORK", "")
	t.Setenv("GORGEOUS_OFFLINE", "")
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != "GET" || r.Referer() != "" {
			t.Errorf("wrong verb or leaked referrer")
		}
		if r.URL.Path != "/storage" && (r.Header.Get("X-Gorgeous-Delta") != "GTD1" || r.Header.Get("Accept") != "application/json, application/zip") {
			t.Errorf("missing editor negotiation headers")
		}
		switch r.URL.Path {
		case "/api/v1/downloads/one-use":
			http.Redirect(w, r, "/storage?access=private", http.StatusFound)
		case "/storage", "/full":
			w.Header().Set("Content-Type", "application/zip")
			w.Write(payload.Bytes())
		case "/downgrade":
			http.Redirect(w, r, "http://"+r.Host+"/storage", http.StatusFound)
		case "/unsupported":
			w.WriteHeader(http.StatusNotAcceptable)
		case "/corrupt":
			w.Write([]byte("not a ZIP"))
		default:
			t.Error("unexpected request")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	old := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = old }()
	for _, tc := range []struct {
		name, path string
		code       int
		requests   int32
	}{
		{"signed URL", "/full?key=private", 0, 1},
		{"opaque redirect", "/api/v1/downloads/one-use", 0, 2},
		{"unknown argument", "/full", 2, 0},
		{"unsafe plugin", "/full", 2, 0},
		{"invalid origin", "/full", 2, 0},
		{"missing consent", "/full", 5, 0},
		{"offline flag", "/full", 5, 0},
		{"offline environment", "/full", 5, 0},
		{"bad signature", "/full", 3, 0},
		{"altered URL", "/full", 3, 0},
		{"wrong opaque origin", "/api/v1/downloads/one-use", 3, 0},
		{"opaque query", "/api/v1/downloads/one-use?leak=private", 3, 0},
		{"stdin oversized", "/full", 3, 0},
		{"multiple values", "/full", 3, 0},
		{"unsupported", "/unsupported", 4, 1},
		{"corrupt", "/corrupt", 1, 1},
		{"signed invalid ZIP", "/corrupt", 1, 1},
		{"TLS downgrade", "/downgrade", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, k := range []string{"LOCALAPPDATA", "XDG_CACHE_HOME", "HOME"} {
				t.Setenv(k, root)
			}
			dir := t.TempDir()
			output := filepath.Join(dir, "payload.zip")
			args := []string{"--output", output, "--target-plugin", "GorgeousCore", "--allow-network"}
			release := api.InstallerUpdateResponse{LatestVersion: "1.2", DownloadUrl: server.URL + tc.path, ChecksumSha256: digest}
			release.DownloadToken = release.DownloadUrl
			if strings.HasPrefix(tc.path, "/api/") {
				release.DownloadToken = "one-use"
				if tc.name != "wrong opaque origin" {
					args = append(args, "--api-origin", server.URL)
				}
			}
			if tc.name == "signed invalid ZIP" {
				release.ChecksumSha256 = fmt.Sprintf("%x", sha256.Sum256([]byte("not a ZIP")))
			}
			msg := "gorgeous-release-v1\n" + release.DownloadToken + "\n1.2\n" + release.ChecksumSha256 + "\n"
			release.SignatureEd25519 = base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(msg)))
			switch tc.name {
			case "unknown argument":
				args = append(args, "--token=private")
			case "unsafe plugin":
				args[3] = "../GorgeousCore"
			case "invalid origin":
				args = append(args, "--api-origin", server.URL+"/api/v1")
			case "missing consent":
				args = args[:4]
			case "offline flag":
				args = append(args, "--offline")
			case "offline environment":
				t.Setenv("GORGEOUS_OFFLINE", "1")
			case "bad signature":
				release.SignatureEd25519 = ""
			case "altered URL":
				release.DownloadUrl += "?other=private"
			}
			data, err := json.Marshal(release)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "multiple values" {
				data = append(data, []byte("{}")...)
			}
			if tc.name == "stdin oversized" {
				data = append(data, bytes.Repeat([]byte(" "), 64<<10)...)
			}
			hits.Store(0)
			var progress bytes.Buffer
			code := prepareUpdate(args, bytes.NewReader(data), &progress)
			if code != tc.code || hits.Load() != tc.requests {
				t.Fatalf("exit %d, requests %d, expected %d and %d", code, hits.Load(), tc.code, tc.requests)
			}
			if os.Getenv("GORGEOUS_ALLOW_NETWORK") != "" {
				t.Fatal("consent changed outside invocation")
			}
			files, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if code != 0 {
				if len(files) != 0 || strings.Contains(progress.String(), "READY") {
					t.Fatal("invalid update published")
				}
				if progress.String() != "" && progress.String() != "FETCH\n" && progress.String() != "FETCH\nVERIFY\n" {
					t.Fatal("unexpected output")
				}
				return
			}
			if len(files) != 1 || progress.String() != "FETCH\nVERIFY\nREADY\n" {
				t.Fatal("unexpected output or progress")
			}
			content, err := os.ReadFile(output)
			if err != nil || !bytes.Equal(content, payload.Bytes()) {
				t.Fatal("wrong output")
			}
			cache, err := deltacache.Path("editor", "GorgeousCore")
			if err != nil || deltacache.Verify(cache, digest) != nil {
				t.Fatal("full update was not cached")
			}
		})
	}
}
