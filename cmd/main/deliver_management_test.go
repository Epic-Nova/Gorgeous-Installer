package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	aeszip "github.com/yeka/zip"
	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/publishing"
)

func encryptedDeliveryZIP(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := aeszip.NewWriter(&buf)
	payload, err := writer.Encrypt("Test/Test.uplugin", "fixture", aeszip.AES256Encryption)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = payload.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDeliveryActionsAcrossAllKinds(t *testing.T) {
	_, file := deliveryFixture(t)
	pluginArchive := filepath.Join(t.TempDir(), "plugin.zip")
	if err := os.WriteFile(pluginArchive, encryptedDeliveryZIP(t), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORGEOUS_OFFLINE", "1")
	for _, scope := range []string{"public-demo", "system", "integration-pack"} {
		for _, kind := range api.ReleaseKinds(scope) {
			for _, action := range []string{"deliver", "list", "register", "update", "promote", "delete"} {
				plugin := "GorgeousCore"
				if kind == "installer-source" {
					plugin = "GorgeousInstaller-Source"
				}
				if kind == "installer-binary" {
					plugin = "GorgeousInstaller-Bin"
				}
				args := []string{"--action", action, "--kind", kind, "--plugin", plugin}
				if scope == "integration-pack" {
					args = append(args, "--pack-id", "Bridge")
				}
				if action != "list" && !(action == "deliver" && scope == "public-demo") {
					args = append(args, "--version", "3")
				}
				if action == "deliver" || action == "register" || action == "update" {
					path := file
					if kind == "encrypted-plugin" {
						path = pluginArchive
					}
					args = append(args, "--file", path)
				}
				var output bytes.Buffer
				code := runDelivery(context.Background(), args, &output, &output, nil)
				if code != 0 || !strings.Contains(output.String(), "Preview only") || !strings.Contains(output.String(), kind) {
					t.Fatalf("%v returned %d %q", args, code, output.String())
				}
			}
		}
	}
}

func TestDeliveryPreparedActions(t *testing.T) {
	manifest, _ := deliveryFixture(t)
	for _, action := range []string{"register", "update"} {
		var output bytes.Buffer
		args := []string{"--action", action, "--version", "4", "--release", manifest}
		code := runDelivery(context.Background(), args, &output, &output, nil)
		if code != 0 || !strings.Contains(output.String(), "public/demos/GorgeousLoadingscreens/Example.zip.sha256") || !strings.Contains(output.String(), "demo") {
			t.Fatalf("prepared %s failed: %s", action, output.String())
		}
	}
	t.Setenv("GORGEOUS_OFFLINE", "1")
	for _, args := range [][]string{
		{"--action", "list", "--kind", "demo", "--plugin", "Game", "--apply", "--allow-network"},
		{"--action", "delete", "--kind", "integration-pack", "--plugin", "Game", "--version", "1", "--apply"},
		{"--action", "update", "--version", "1", "--release", manifest, "--upload"},
		{"--action", "promote", "--plugin", "Game", "--version", "1", "--kind", "installer-binary"},
		{"--action", "list", "--version", "1", "--kind", "demo", "--plugin", "Game"},
		{"--action", "delete", "--kind", "demo", "--plugin", "Core", "--version", "4", "--file", "unused.zip"},
	} {
		var output bytes.Buffer
		code := runDelivery(context.Background(), args, &output, &output, func(string) (string, error) { t.Fatal("unexpected hardware operation"); return "", nil })
		if code == 0 {
			t.Fatalf("invalid command succeeded %v", args)
		}
	}
}

func TestIntegrationUpdateOverLocalHTTPS(t *testing.T) {
	_, file := deliveryFixture(t)
	files := []string{file, file + ".sha256"}
	prefix := "integration-packs/Core/Dialogue/v1/"
	upload := "Gorgeous Release Upload\nChallenge upload-id\nScope integration-pack"
	manage := "Gorgeous Release Management\nChallenge manage-id\nAction register\nScope integration-pack\nKind integration-pack\nPlugin Core\nPack Dialogue\nVersion v1"
	var grants []map[string]any
	var keys []string
	var puts atomic.Int32
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encode := json.NewEncoder(w)
		switch r.URL.Path {
		case "/releases/upload-challenge", "/releases/manage-challenge":
			id, msg, action := "upload-id", upload, ""
			var request api.ReleaseAction
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Artifacts) != 2 || request.Artifacts[0].Kind != "" || request.Artifacts[1].Kind != "" {
				t.Error("unexpected private artifact fields")
			}
			if r.URL.Path == "/releases/manage-challenge" {
				if puts.Load() != 2 {
					t.Error("registered before all uploads completed")
				}
				id, msg, action = "manage-id", manage, "register"
			}
			encode.Encode(map[string]any{"Success": true, "Action": action, "Scope": "integration-pack", "Keys": keys, "ChallengeId": id, "Challenge": msg})
		case "/releases/upload-urls", "/releases/manage":
			var proof map[string]string
			if err := json.NewDecoder(r.Body).Decode(&proof); err != nil {
				t.Error(err)
			}
			if r.URL.Path == "/releases/upload-urls" {
				if proof["signature"] != "signed-upload" || proof["challenge_id"] != "upload-id" {
					t.Error("wrong upload proof")
				}
				encode.Encode(map[string]any{"Success": true, "Uploads": grants})
			} else {
				if proof["signature"] != "signed-registry" || proof["challenge_id"] != "manage-id" {
					t.Error("wrong registry proof")
				}
				encode.Encode(map[string]any{"Success": true, "Releases": []api.StoredRelease{{Version: "v1", Scope: "integration-pack", Kind: "integration-pack", PackID: "Dialogue", Plugin: "Core"}}})
			}
		case "/objects/Example.zip", "/objects/Example.zip.sha256":
			body, err := io.ReadAll(r.Body)
			sum := sha256.Sum256(body)
			if err != nil || r.Method != "PUT" || r.Header.Get("X-Amz-Checksum-Sha256") != base64.StdEncoding.EncodeToString(sum[:]) {
				t.Error("incorrect request body")
			}
			puts.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer server.Close()
	prev, transport := api.BaseURL, http.DefaultTransport
	api.BaseURL, http.DefaultTransport = server.URL, server.Client().Transport
	defer func() { api.BaseURL, http.DefaultTransport = prev, transport }()
	for _, path := range files {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(path)
		key := prefix + name
		keys = append(keys, key)
		digest := sha256.Sum256(b)
		row := fmt.Sprintf("\n%x %d %s", digest, len(b), key)
		upload += row
		manage += row
		grants = append(grants, map[string]any{
			"Name": name, "Key": key, "UploadUrl": server.URL + "/objects/" + name,
			"Headers": map[string]string{"x-amz-checksum-sha256": base64.StdEncoding.EncodeToString(digest[:])},
		})
	}
	t.Setenv("GORGEOUS_OFFLINE", "")
	t.Setenv("GORGEOUS_ALLOW_NETWORK", "")
	var output bytes.Buffer
	var calls int
	code := runDelivery(context.Background(), []string{"--action", "update", "--kind", "integration-pack", "--plugin", "Core", "--pack-id", "Dialogue", "--version", "1", "--file", file, "--apply", "--allow-network"}, &output, &output, func(message string) (string, error) {
		calls++
		if calls == 1 && message == upload {
			return "signed-upload", nil
		}
		if calls == 2 && message == manage && puts.Load() == 2 {
			return "signed-registry", nil
		}
		return "", fmt.Errorf("unexpected authorization %d", calls)
	})
	if code != 0 || calls != 2 || puts.Load() != 2 || !strings.Contains(output.String(), "Registry register completed") || os.Getenv("GORGEOUS_ALLOW_NETWORK") != "" {
		t.Fatalf("unexpected delivery result %d: %s", code, output.String())
	}
}

func TestMixedPublicDeliveryOverLocalHTTPS(t *testing.T) {
	manifest, _ := deliveryFixture(t)
	release, err := publishing.LoadRelease(manifest)
	if err != nil {
		t.Fatal(err)
	}
	products := []struct {
		name, kind string
		body       []byte
	}{
		{"Lab.exe", "example", []byte("installer")},
		{"Plugin.zip", "plugin", encryptedDeliveryZIP(t)},
	}
	for _, product := range products {
		checksum := []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(product.body), product.name))
		for suffix, data := range map[string][]byte{"": product.body, ".sha256": checksum} {
			name := product.name + suffix
			if err := os.WriteFile(filepath.Join(filepath.Dir(manifest), name), data, 0600); err != nil {
				t.Fatal(err)
			}
			release.Artifacts = append(release.Artifacts, publishing.Artifact{Path: name, Kind: product.kind, Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))})
		}
	}
	save := func() {
		b, err := json.Marshal(release)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(manifest, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save()
	kinds := []string{"demo", "example", "encrypted-plugin"}
	folders := []string{"demos", "examples", "plugins"}
	groups, err := (deliveryOptions{release: manifest, action: "update", version: "2"}).plan()
	if err != nil || len(groups) != 3 {
		t.Fatalf("registry groups: %v, %v", groups, err)
	}
	batch, err := deliveryBatch(groups)
	if err != nil || len(batch.Artifacts) != 6 {
		t.Fatalf("update did not consolidate the inventory: %v", err)
	}
	var keys []string
	message := "Gorgeous Release Upload\nChallenge mixed-id\nScope public-demo"
	for i, a := range release.Artifacts {
		key := "public/" + folders[i/2] + "/GorgeousLoadingscreens/" + a.Path
		keys = append(keys, key)
		message += fmt.Sprintf("\n%s %d %s", a.SHA256, a.Size, key)
		if got, err := api.ReleaseUploadKey(batch, a.Path); err != nil || got != key || groups[i/2].Kind != kinds[i/2] {
			t.Fatalf("update preview %s, expected %s", got, key)
		}
	}
	var puts atomic.Int32
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := json.NewEncoder(w)
		switch r.URL.Path {
		case "/releases/upload-challenge":
			var upload api.ReleaseUpload
			body, err := io.ReadAll(r.Body)
			if err != nil || json.Unmarshal(body, &upload) != nil || upload.Scope != "public-demo" || upload.Plugin != release.Slug || len(upload.Artifacts) != 6 || bytes.Contains(body, []byte(`"key"`)) || bytes.Count(body, []byte(`"kind"`)) != 6 {
				t.Error("wrong mixed upload challenge")
			}
			for i, a := range upload.Artifacts {
				if i >= 6 || a.Kind != kinds[i/2] || a.Name != release.Artifacts[i].Path {
					t.Errorf("wrong artifact: %#v", a)
				}
			}
			out.Encode(map[string]any{"Success": true, "ChallengeId": "mixed-id", "Scope": "public-demo", "Keys": keys, "Challenge": message})
		case "/releases/upload-urls":
			var grants []map[string]any
			for i, a := range release.Artifacts {
				b, err := os.ReadFile(filepath.Join(filepath.Dir(manifest), a.Path))
				if err != nil {
					t.Error(err)
				}
				digest := sha256.Sum256(b)
				grants = append(grants, map[string]any{"Name": a.Path, "Key": keys[i], "UploadUrl": server.URL + "/objects/" + a.Path, "Headers": map[string]string{"x-amz-checksum-sha256": base64.StdEncoding.EncodeToString(digest[:])}})
			}
			out.Encode(map[string]any{"Success": true, "Uploads": grants})
		default:
			if r.Method != "PUT" || !strings.HasPrefix(r.URL.Path, "/objects/") {
				t.Error("unexpected request", r.URL.Path)
			}
			puts.Add(1)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	prev, transport := api.BaseURL, http.DefaultTransport
	api.BaseURL, http.DefaultTransport = server.URL, server.Client().Transport
	defer func() { api.BaseURL, http.DefaultTransport = prev, transport }()
	t.Setenv("GORGEOUS_OFFLINE", "")
	t.Setenv("GORGEOUS_ALLOW_NETWORK", "")
	var output bytes.Buffer
	calls := 0
	code := runDelivery(context.Background(), []string{"--release", manifest, "--upload", "--allow-network"}, &output, &output, func(text string) (string, error) {
		calls++
		if text != message {
			t.Fatal("wrong signed text")
		}
		return "signed", nil
	})
	if code != 0 || calls != 1 || puts.Load() != 6 {
		t.Fatalf("delivery returned %d: %s", code, output.String())
	}
	for _, key := range keys {
		if !strings.Contains(output.String(), key) {
			t.Errorf("missing preview: %s", key)
		}
	}
	for _, wrong := range []string{"", "unknown", "example", "encrypted-plugin"} {
		release.Artifacts[1].Kind = wrong
		save()
		if _, err := publishing.LoadRelease(manifest); err == nil {
			t.Errorf("accepted invalid demo checksum kind %q", wrong)
		}
	}
}

func TestDeliveryManifestFilteringAndMultipleSelections(t *testing.T) {
	manifest, file := deliveryFixture(t)
	another := filepath.Join(t.TempDir(), "Demo.exe")
	if err := os.WriteFile(another, []byte("launcher"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--action", "register", "--release", manifest, "--version", "1", "--kind", "demo"}, 0, "2 files"},
		{[]string{"--action", "update", "--release", manifest, "--version", "1", "--kind", "example"}, 1, "no files"},
		{[]string{"--action", "register", "--release", manifest, "--version", "1", "--kind", "system"}, 2, "file-specific"},
		{[]string{"--kind", "demo", "--plugin", "Core", "--file", file, "--file", another}, 0, "3 files"},
		{[]string{"--kind", "demo", "--plugin", "Core", "--file", file, "--file", file}, 1, "duplicate"},
		{[]string{"--kind", "encrypted-plugin", "--plugin", "Core", "--file", file}, 1, "descriptor"},
	} {
		var buf bytes.Buffer
		code := runDelivery(context.Background(), test.args, &buf, &buf, nil)
		if code != test.code || !strings.Contains(buf.String(), test.want) {
			t.Fatalf("command %v, code %d, output %s", test.args, code, buf.String())
		}
	}
}
