package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorgeous-installer/internal/publishing"
)

func deliveryFixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	payload, err := writer.Create("demo.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = payload.Write([]byte("demo contents")); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	file := write("Example.zip", data)
	sidecar := []byte(fmt.Sprintf("%x  Example.zip\n", sha256.Sum256(data)))
	write("Example.zip.sha256", sidecar)
	r := publishing.Release{Slug: "GorgeousLoadingscreens", Name: "Loading Screens"}
	for i, b := range [][]byte{data, sidecar} {
		a := publishing.Artifact{Path: []string{"Example.zip", "Example.zip.sha256"}[i], Kind: "demo", Size: int64(len(b)), SHA256: fmt.Sprintf("%x", sha256.Sum256(b))}
		r.Artifacts = append(r.Artifacts, a)
	}
	manifest, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return write("release.json", manifest), file
}

func TestDeliveryPreviewAndConsent(t *testing.T) {
	manifest, file := deliveryFixture(t)
	t.Setenv("GORGEOUS_OFFLINE", "")
	t.Setenv("GORGEOUS_ALLOW_NETWORK", "")
	var out, diagnostic bytes.Buffer
	sign := func(string) (string, error) {
		t.Fatal("preview or invalid command attempted PIV signing")
		return "", nil
	}
	for _, test := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"--release", manifest}, 0, "public/demos/GorgeousLoadingscreens/Example.zip.sha256"},
		{[]string{"--release", manifest, "--allow-network"}, 0, "Preview only"},
		{[]string{"--file", file, "--scope", "system", "--plugin", "GorgeousCore", "--version", "GT-C-1-Beta-1-General"}, 0, "systems/GorgeousCore/vGT-C-1-Beta-1-General/Example.zip"},
		{[]string{"--file", file, "--scope", "integration-pack", "--plugin", "Core", "--version", "v4", "--pack-id", "Example"}, 0, "integration-packs/Core/Example/v4/Example.zip.sha256"},
		{[]string{"--release", manifest, "--upload"}, 1, "Upload disabled"},
		{[]string{"--release", manifest, "--upload", "--offline", "--allow-network"}, 1, "Upload disabled"},
		{[]string{"--release", manifest, "--file", file}, 2, "exactly one"},
		{[]string{"--release", manifest, "--version", "4"}, 2, "file-specific"},
		{[]string{"--file", file, "--plugin", "GorgeousCore", "--scope", "system"}, 2, "version"},
		{[]string{"--pin", "not-a-real-pin"}, 2, "flag provided"},
		{[]string{"--help"}, 0, "Usage of deliver"},
	} {
		out.Reset()
		diagnostic.Reset()
		code := runDelivery(context.Background(), test.args, &out, &diagnostic, sign)
		all := out.String() + diagnostic.String()
		if code != test.code || !strings.Contains(all, test.want) || strings.Contains(all, "not-a-real-pin") {
			t.Fatalf("%v returned %d, output %q", test.args, code, all)
		}
	}
	if os.Getenv("GORGEOUS_ALLOW_NETWORK") != "" {
		t.Fatal("preview persisted network consent")
	}
	if code := runDelivery(context.Background(), []string{"--release", manifest, "--upload", "--allow-network"}, &out, &diagnostic, nil); code != 1 || !strings.Contains(diagnostic.String(), "interactive terminal") {
		t.Fatal("upload attempted without terminal")
	}
	t.Setenv("GORGEOUS_OFFLINE", "1")
	if code := runDelivery(context.Background(), []string{"--release", manifest, "--upload", "--allow-network"}, &out, &diagnostic, sign); code != 1 {
		t.Fatal("inherited offline mode ignored")
	}
}

func TestDeliveryRejectsEditedFiles(t *testing.T) {
	manifest, file := deliveryFixture(t)
	if err := os.WriteFile(file, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--release", manifest}, {"--file", file, "--plugin", "GorgeousLoadingscreens", "--scope", "public-demo"}} {
		var buf bytes.Buffer
		if code := runDelivery(context.Background(), args, &buf, &buf, nil); code != 1 || strings.Contains(buf.String(), "Preview only") {
			t.Fatalf("accepted stale artifact: %v %s", args, buf.String())
		}
	}
}
