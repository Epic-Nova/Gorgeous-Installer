//go:build cgo

package ui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"fyne.io/fyne/v2/test"
	aeszip "github.com/yeka/zip"
	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/publishing"
)

func releaseZIPFixture(t *testing.T, plugin bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := aeszip.NewWriter(&buf)
	header := &aeszip.FileHeader{Name: "Readme.txt", Method: aeszip.Deflate}
	if plugin {
		header.Name = "Sample/Sample.uplugin"
		header.SetPassword("fixture")
		header.SetEncryptionMethod(aeszip.AES256Encryption)
	}
	file, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestPublisherAllReleaseTypesReachEveryOperation(t *testing.T) {
	t.Setenv("GORGEOUS_OFFLINE", "1")
	app := test.NewApp()
	defer app.Quit()
	dir := t.TempDir()
	path, encrypted := filepath.Join(dir, "Example.zip"), filepath.Join(dir, "Plugin.zip")
	if err := os.WriteFile(path, releaseZIPFixture(t, false), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(encrypted, releaseZIPFixture(t, true), 0600); err != nil {
		t.Fatal(err)
	}
	expected := []string{"demo", "example", "encrypted-plugin", "content-example", "project-example", "game-feature-example", "system", "content", "code", "hybrid", "plugin-update", "installer-source", "installer-binary", "integration-pack"}
	for _, operation := range []string{"deliver", "register", "list"} {
		f := newReleaseFields(operation)
		f.bind(func() {})
		for _, kind := range expected {
			t.Run(operation+"/"+kind, func(t *testing.T) {
				if !slices.Contains(f.kinds, kind) {
					t.Fatal("missing option")
				}
				f.mode.SetSelected(releaseKindLabel(kind))
				if f.kind() != kind {
					t.Fatal("incorrect selected kind")
				}
				if f.version.Text != "" || f.pack.Text != "" {
					t.Fatal("previous target leaked")
				}
				if !f.plugin.Disabled() {
					f.plugin.SetText("GorgeousCore")
				}
				if f.packRow.Visible() != (kind == "integration-pack") {
					t.Fatal("pack ID visibility")
				}
				public := api.ReleaseScope(kind) == "public-demo"
				if f.versionRow.Visible() != (operation == "register" || operation == "deliver" && !public) {
					t.Fatal("version visibility")
				}
				f.version.SetText("GT-C-1-Beta-1-General")
				f.pack.SetText("Inventory")
				file := path
				if kind == "encrypted-plugin" {
					file = encrypted
				}
				target := f.request(file)
				if operation == "list" {
					action := target.action("list")
					if err := api.ValidateReleaseAction(action); err != nil {
						t.Fatal(err)
					}
					action.Version = "v1"
					for _, op := range []string{"promote", "delete"} {
						action.Action = op
						if err := api.ValidateReleaseAction(action); err != nil {
							t.Fatal(err)
						}
					}
					return
				}
				plan, err := planReleaseFiles(target, operation == "register")
				if err != nil {
					t.Fatal(err)
				}
				if (plan.register != nil) != (operation == "register") || len(plan.keys) != 1 {
					t.Fatal("incorrect delivery plan")
				}
				if plan.register != nil && plan.register.Kind != kind {
					t.Fatal("wrong registration type")
				}
				if public != (plan.upload.Version == "") {
					t.Fatal("incorrect storage version")
				}
				if public {
					dir := "examples"
					if kind == "demo" {
						dir = "demos"
					} else if kind == "encrypted-plugin" {
						dir = "plugins"
					}
					if want := "public/" + dir + "/GorgeousCore/" + filepath.Base(file); plan.keys[0] != want {
						t.Fatalf("destination %s, expected %s", plan.keys[0], want)
					}
				}
			})
		}
	}
	if _, err := planReleaseFiles(deliveryInput{"encrypted-plugin", path, "Sample", "v1", ""}, true); err == nil {
		t.Fatal("ordinary archive accepted as encrypted plugin")
	}
	if _, err := planReleaseFiles(deliveryInput{"integration-pack", path, "Sample", "v1", ""}, true); err == nil {
		t.Fatal("integration without ID accepted")
	}
}

func TestPreparedInventoryPreviewsPublicFoldersAndExampleSubtypes(t *testing.T) {
	t.Setenv("GORGEOUS_OFFLINE", "1")
	dir := t.TempDir()
	path := filepath.Join(dir, "release.json")
	release := publishing.Release{Name: "Test", Slug: "Core"}
	var want []string
	for _, file := range []struct{ kind, folder, name string }{
		{"demo", "demos", "Preview.zip"},
		{"example", "examples", "Lab.zip"},
		{"plugin", "plugins", "Core.zip"},
	} {
		data := releaseZIPFixture(t, file.kind == "plugin")
		for _, suffix := range []string{"", ".sha256"} {
			if suffix != "" {
				data = []byte(fmt.Sprintf("%x  %s\n", sha256.Sum256(data), file.name))
			}
			name := file.name + suffix
			if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
				t.Fatal(err)
			}
			release.Artifacts = append(release.Artifacts, publishing.Artifact{Kind: file.kind, Path: name, Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))})
			want = append(want, "public/"+file.folder+"/Core/"+name)
		}
	}
	raw, err := json.Marshal(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	plan, err := planDelivery(deliveryInput{mode: deliveryInventory, path: path})
	if err != nil || !slices.Equal(plan.keys, want) {
		t.Fatalf("invalid prepared preview: %#v %v", plan, err)
	}
	for _, kind := range api.ReleaseKinds("public-demo") {
		offset := 2
		if kind == "demo" {
			offset = 0
		} else if kind == "encrypted-plugin" {
			offset = 4
		}
		plan, err := planReleaseFiles(deliveryInput{mode: kind, path: path, version: "2"}, true)
		if err != nil || !slices.Equal(plan.keys, want[offset:offset+2]) || plan.register.Kind != kind ||
			plan.upload.Artifacts[0].Kind != kind || plan.upload.Artifacts[1].Kind != kind {
			t.Fatalf("invalid %s preview: %#v %v", kind, plan, err)
		}
	}
}

func TestSignedUpdateOrderAndRecovery(t *testing.T) {
	for _, tc := range []struct {
		name                                     string
		register, upload, failSend, failRegister bool
		want                                     string
		sent                                     bool
	}{
		{"deliver", false, false, false, false, "U", true},
		{"register only", true, false, false, false, "R", false},
		{"combined update", true, true, false, false, "UR", true},
		{"failed upload prevents registration", true, true, true, false, "U", false},
		{"registration failure preserves delivery", true, true, false, true, "UR", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := deliveryPlan{uploadFirst: tc.upload}
			if tc.register {
				plan.register = &api.ReleaseAction{}
			}
			order := ""
			sent, err := plan.execute(context.Background(), func() error {
				order += "U"
				if tc.failSend {
					return errors.New("send")
				}
				return nil
			}, func() error {
				order += "R"
				if tc.failRegister {
					return errors.New("register")
				}
				return nil
			})
			if sent != tc.sent || order != tc.want || (err != nil) != (tc.failSend || tc.failRegister) {
				t.Fatalf("sent %v order %s error %v", sent, order, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := deliveryPlan{uploadFirst: true, register: &api.ReleaseAction{}}
	sent, err := d.execute(ctx, func() error { cancel(); return nil }, func() error { t.Fatal("registered after cancellation"); return nil })
	if !sent || !errors.Is(err, context.Canceled) {
		t.Fatal("missing partial status")
	}
}
