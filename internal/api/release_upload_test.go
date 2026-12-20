package api

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func releaseTestZip(t *testing.T, name string) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	w, err := writer.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("sample contents")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPublicUploadRejectsOldPlaintextPlugins(t *testing.T) {
	p := filepath.Join(t.TempDir(), "OldRelease.zip")
	if err := os.WriteFile(p, releaseTestZip(t, "Sample/Sample.uplugin"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := CheckPublicArchive(p); err == nil {
		t.Fatal("accepted unencrypted plugin ZIP")
	}
}

func TestReleaseUploadKey(t *testing.T) {
	for _, test := range []struct {
		in         ReleaseUpload
		name, want string
	}{
		{ReleaseUpload{Scope: "public-demo", Plugin: "GorgeousLoadingScreens"}, "GT-L.zip.sha256", "public/demos/GorgeousLoadingscreens/GT-L.zip.sha256"},
		{ReleaseUpload{Scope: "system", Plugin: "GorgeousCore", Version: "GT-C-1-Beta-1-General"}, "Core.zip", "systems/GorgeousCore/vGT-C-1-Beta-1-General/Core.zip"},
		{ReleaseUpload{Scope: "integration-pack", Plugin: "GorgeousCore", Version: "v2", PackID: "g-lab"}, "Linux.tar.gz", "integration-packs/GorgeousCore/g-lab/v2/Linux.tar.gz"},
		{ReleaseUpload{Scope: "system", Plugin: "../secret", Version: "v2"}, "file.zip", ""},
		{ReleaseUpload{Scope: "system", Plugin: "Core", Version: "v2"}, "../secret.zip", ""},
		{ReleaseUpload{Scope: "system", Plugin: "Core", Version: "v2"}, "file.ini", ""},
		{ReleaseUpload{Scope: "system", Plugin: "Core", Version: "v2"}, "unsafe..zip", ""},
		{ReleaseUpload{Scope: "public-demo", Plugin: "Core"}, "file.zip", "public/demos/Core/file.zip"},
		{ReleaseUpload{Scope: "public-demo", Kind: "project-example", Plugin: "Core"}, "Lab.exe", "public/examples/Core/Lab.exe"},
		{ReleaseUpload{Scope: "public-demo", Kind: "encrypted-plugin", Plugin: "Core"}, "Core.zip.sha256", "public/plugins/Core/Core.zip.sha256"},
		{ReleaseUpload{Scope: "public-demo", Kind: "encrypted-plugin", Plugin: "Core"}, "Core.exe.sha256", ""},
		{ReleaseUpload{Scope: "public-demo", Kind: "system", Plugin: "Core"}, "Core.zip", ""},
		{ReleaseUpload{Scope: "public-demo", Plugin: "../Core"}, "file.zip", ""},
		{ReleaseUpload{Scope: "integration-pack", Plugin: "Core", Version: "v2"}, "file.zip", ""},
	} {
		got, err := ReleaseUploadKey(test.in, test.name)
		if got != test.want || (err == nil) != (test.want != "") {
			t.Errorf("key %q got %q, err %v, want %q", test.name, got, err, test.want)
		}
	}
}

func TestReleaseUploadLocalHTTPS(t *testing.T) {
	for _, scenario := range []string{"success", "changed", "changed-after-sign", "duplicate", "offline", "wrong-scope", "wrong-key", "wrong-hash", "cancel-sign", "missing-url", "bad-checksum", "insecure", "redirect", "put-error"} {
		t.Run(scenario, func(t *testing.T) {
			tmp := t.TempDir()
			data := releaseTestZip(t, "Demo.txt")
			in := ReleaseUpload{Scope: "public-demo", Plugin: "GorgeousLoadingscreens"}
			keys := []string{"public/demos/GorgeousLoadingscreens/Demo.zip", "public/demos/GorgeousLoadingscreens/Demo.zip.sha256"}
			for _, name := range []string{"Demo.zip", "Demo.zip.sha256"} {
				p := filepath.Join(tmp, name)
				if err := os.WriteFile(p, data, 0600); err != nil {
					t.Fatal(err)
				}
				a, err := NewUploadArtifact(p)
				if err != nil {
					t.Fatal(err)
				}
				in.Artifacts = append(in.Artifacts, a)
			}
			hash := sha256.Sum256(data)
			header := base64.StdEncoding.EncodeToString(hash[:])
			challenge := "Gorgeous Release Upload\nChallenge fixture-id\nScope public-demo"
			for _, key := range keys {
				challenge += fmt.Sprintf("\n%x %d %s", hash, len(data), key)
			}
			var requests, signs, puts, progress atomic.Int32
			var server *httptest.Server
			server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				encode := json.NewEncoder(w)
				switch r.Method + " " + r.URL.Path {
				case "POST /releases/upload-challenge":
					body, err := io.ReadAll(r.Body)
					if err != nil || bytes.Contains(bytes.ToLower(body), []byte("path")) || bytes.Contains(body, []byte(tmp)) {
						t.Errorf("challenge leaked local path or was unreadable: %v", err)
					}
					var desc ReleaseUpload
					if err := json.Unmarshal(body, &desc); err != nil || len(desc.Artifacts) != 2 || desc.Artifacts[0].SHA256 != fmt.Sprintf("%x", hash) ||
						desc.Artifacts[0].Kind != "demo" || desc.Artifacts[1].Kind != "demo" {
						t.Errorf("wrong manifest %s", body)
					}
					out := uploadChallenge{Success: true, ChallengeID: "fixture-id", Challenge: challenge, Scope: in.Scope, Keys: slices.Clone(keys)}
					switch scenario {
					case "wrong-scope":
						out.Scope = "system"
					case "wrong-key":
						out.Keys[1] = "systems/other/Demo.zip"
					case "wrong-hash":
						out.Challenge += "\nextra"
					}
					encode.Encode(out)
				case "POST /releases/upload-urls":
					var body map[string]string
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["signature"] != "fixture-signature" || body["challenge_id"] != "fixture-id" {
						t.Error("wrong challenge proof")
					}
					uploads := []map[string]any{}
					for i, key := range keys {
						href := fmt.Sprintf("%s/put/%d?signature=do-not-log", server.URL, i)
						target := map[string]any{"Name": in.Artifacts[i].Name, "Key": key, "UploadUrl": href}
						headers := map[string]string{"Content-Type": "application/octet-stream", "Content-Length": fmt.Sprint(len(data)), "x-amz-checksum-sha256": header}
						if i == 1 {
							switch scenario {
							case "bad-checksum":
								headers["x-amz-checksum-sha256"] = "wrong"
							case "insecure":
								target["UploadUrl"] = "http://127.0.0.1/unsafe"
							case "missing-url":
								continue
							}
						}
						target["Headers"] = headers
						uploads = append(uploads, target)
					}
					// Storage may return URLs in a different order than requested.
					slices.Reverse(uploads)
					encode.Encode(map[string]any{"Success": true, "Uploads": uploads})
				case "PUT /put/0", "PUT /put/1":
					puts.Add(1)
					body, err := io.ReadAll(r.Body)
					if err != nil || !bytes.Equal(body, data) || r.ContentLength != int64(len(data)) || r.Header.Get("X-Amz-Checksum-Sha256") != header || r.Header.Get("Content-Type") != "application/octet-stream" {
						t.Error("wrong upload body or signed headers")
					}
					switch scenario {
					case "redirect":
						http.Redirect(w, r, server.URL+"/must-not-follow", http.StatusTemporaryRedirect)
					case "put-error":
						http.Error(w, "do-not-log", http.StatusForbidden)
					default:
						w.WriteHeader(http.StatusOK)
					}
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
			}))
			defer server.Close()
			oldURL, oldTransport := BaseURL, http.DefaultTransport
			BaseURL, http.DefaultTransport = server.URL, server.Client().Transport
			defer func() { BaseURL, http.DefaultTransport = oldURL, oldTransport }()
			t.Setenv("GORGEOUS_ALLOW_NETWORK", "1")
			t.Setenv("GORGEOUS_OFFLINE", "")
			mutate := func() {
				if err := os.WriteFile(in.Artifacts[0].Path, []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch scenario {
			case "changed":
				mutate()
			case "duplicate":
				in.Artifacts[1] = in.Artifacts[0]
			case "offline":
				t.Setenv("GORGEOUS_OFFLINE", "1")
			}
			err := UploadRelease(context.Background(), in, func(text string) (string, error) {
				signs.Add(1)
				if text != challenge {
					t.Error("wrong PIV challenge")
				}
				if scenario == "cancel-sign" {
					return "", context.Canceled
				}
				if scenario == "changed-after-sign" {
					mutate()
				}
				return "fixture-signature", nil
			}, func(_ string, sent, total int64) {
				if sent == total {
					progress.Add(1)
				}
			})
			if scenario == "success" {
				if err != nil || puts.Load() != 2 || signs.Load() != 1 || progress.Load() != 2 {
					t.Fatalf("err %v, puts %d, signs %d, progress %d", err, puts.Load(), signs.Load(), progress.Load())
				}
				return
			}
			if err == nil || strings.Contains(err.Error(), "do-not-log") {
				t.Fatalf("expected sanitized upload error, got %v", err)
			}
			switch scenario {
			case "offline", "changed", "duplicate":
				if requests.Load() != 0 || signs.Load() != 0 {
					t.Fatal("request or signature occurred without valid inventory and consent")
				}
			case "wrong-scope", "wrong-key", "wrong-hash":
				if signs.Load() != 0 {
					t.Fatal("signed unapproved target")
				}
			case "cancel-sign":
				if !errors.Is(err, context.Canceled) || requests.Load() != 1 {
					t.Fatal("did not stop after cancellation")
				}
			case "redirect", "put-error":
				if puts.Load() != 1 {
					t.Fatal("did not stop on failed storage response")
				}
				return
			}
			if puts.Load() != 0 {
				t.Fatal("sent bytes on invalid response")
			}
		})
	}
}
