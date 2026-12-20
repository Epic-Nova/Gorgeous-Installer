package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func storedFixture() (ReleaseInventory, []StoredSelection) {
	files := []StoredSelection{
		{Key: "public/examples/Core/Lab.zip", Size: 42, Kind: "content-example", Version: "2"},
		{Key: "public/examples/Core/Lab.zip.sha256", Size: 80, Kind: "content-example", Version: "v2"},
		{Key: "public/plugins/Core/Core.zip", Size: 73, Kind: "encrypted-plugin", Version: "1"},
		{Key: "public/demos/Play/Start.exe", Size: 76, Kind: "demo", Version: "3"},
	}
	inv := ReleaseInventory{InventoryToken: strings.Repeat("b", 64)}
	for _, file := range files {
		inv.Objects = append(inv.Objects, PublicReleaseObject{Key: file.Key, Size: file.Size, LastModified: "2026-01-01T04:05:06Z"})
	}
	inv.Releases = []StoredRelease{{Scope: "public-demo", Plugin: "Core", Kind: "content-example", Version: "v2", Current: true, Artifacts: []StoredArtifact{{Name: "Old.exe", Key: "public/examples/Core/Old.exe", SHA256: strings.Repeat("a", 64), Size: 300}}}}
	return inv, files
}

func TestStoredRegistrationOverLocalHTTPS(t *testing.T) {
	for _, test := range []string{
		"batch", "single-checksum", "changed-prompt", "changed-key", "changed-kind", "changed-version",
		"changed-size", "invalid-sha", "changed-sha", "expired-inventory", "expired-approval", "expired-proof",
		"cancel", "conflict", "service-error", "missing-existing", "wrong-registry-sha", "promoted", "wrong-group", "duplicate-file",
	} {
		t.Run(test, func(t *testing.T) {
			inv, files := storedFixture()
			if test == "single-checksum" {
				files = files[1:2]
			}
			var evidence []map[string]any
			challenge := "Gorgeous Stored Registration\nChallenge " + browserFixtureID + "\nAction register-stored"
			var approved []StoredArtifact
			for i, file := range files {
				version := "v" + strings.TrimPrefix(file.Version, "v")
				sha := strings.Repeat(fmt.Sprint(i+1), 64)
				evidence = append(evidence, map[string]any{"Key": file.Key, "Kind": file.Kind, "Size": file.Size, "Version": version, "Sha256": sha})
				challenge += fmt.Sprintf("\n%s %s %s %d %s", file.Kind, version, sha, file.Size, file.Key)
				approved = append(approved, StoredArtifact{Name: strings.Split(file.Key, "/")[3], Key: file.Key, SHA256: sha, Size: file.Size})
			}
			releases := []StoredRelease{inv.Releases[0]}
			releases[0].Artifacts = append(slices.Clone(releases[0].Artifacts), approved[:min(2, len(files))]...)
			if len(files) > 2 {
				releases = append(releases,
					StoredRelease{Scope: "public-demo", Plugin: "Core", Kind: "encrypted-plugin", Version: "v1", Artifacts: []StoredArtifact{approved[2]}},
					StoredRelease{Scope: "public-demo", Plugin: "Play", Kind: "demo", Version: "v3", Artifacts: []StoredArtifact{approved[3]}})
			}
			switch test {
			case "changed-prompt":
				challenge += "\nAction promote"
			case "changed-key":
				evidence[0]["Key"] = "public/demos/Core/Lab.zip"
			case "changed-kind":
				evidence[0]["Kind"] = "example"
			case "changed-version":
				evidence[0]["Version"] = "v5"
			case "changed-size":
				evidence[0]["Size"] = 100
			case "invalid-sha":
				evidence[0]["Sha256"] = strings.Repeat("A", 64)
			case "changed-sha":
				evidence[0]["Sha256"] = strings.Repeat("b", 64)
			case "missing-existing":
				releases[0].Artifacts = releases[0].Artifacts[1:]
			case "wrong-registry-sha":
				releases[0].Artifacts[1].SHA256 = strings.Repeat("c", 64)
			case "promoted":
				releases[1].Current = true
			case "wrong-group":
				releases[0].Kind = "example"
			case "duplicate-file":
				releases[0].Artifacts[1] = releases[0].Artifacts[2]
			}
			localPublisherServer(t, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || r.Method != "POST" || r.URL.RawQuery != "" {
					t.Error("wrong request")
				}
				out := json.NewEncoder(w)
				switch r.URL.Path {
				case "/releases/stored-challenge":
					var got struct {
						Token     string            `json:"inventory_token"`
						Artifacts []StoredSelection `json:"artifacts"`
					}
					decoder := json.NewDecoder(strings.NewReader(string(body)))
					decoder.DisallowUnknownFields()
					if err := decoder.Decode(&got); err != nil || got.Token != inv.InventoryToken || !slices.Equal(got.Artifacts, files) {
						t.Error("invalid challenge request")
					}
					for _, name := range []string{"key", "kind", "version", "size"} {
						if strings.Count(string(body), `"`+name+`":`) != len(files) {
							t.Errorf("missing wire field %s", name)
						}
					}
					if test == "expired-inventory" {
						w.WriteHeader(403)
						return
					}
					if test == "service-error" {
						w.WriteHeader(503)
						return
					}
					out.Encode(map[string]any{"Success": true, "ChallengeId": browserFixtureID, "Challenge": challenge, "ExpiresIn": 300, "Artifacts": evidence})
				case "/releases/stored-register":
					var proof map[string]string
					if err := json.Unmarshal(body, &proof); err != nil || len(proof) != 2 || proof["challenge_id"] != browserFixtureID || proof["signature"] != "signed" {
						t.Error("wrong signed proof")
					}
					if test == "conflict" {
						w.WriteHeader(409)
						return
					}
					if test == "expired-proof" {
						w.WriteHeader(403)
						return
					}
					if test == "cancel" || test == "expired-approval" {
						t.Error("submitted a cancelled or expired review")
					}
					out.Encode(map[string]any{"Success": true, "Releases": releases})
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
				}
			})
			ctx := context.Background()
			review, err := ReviewStored(ctx, inv, files)
			if strings.HasPrefix(test, "changed-") || test == "invalid-sha" || test == "expired-inventory" || test == "service-error" {
				if err == nil || review != nil || test == "expired-inventory" && !strings.Contains(err.Error(), "refresh") {
					t.Errorf("accepted invalid challenge: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := review.Artifacts()
			if !slices.Equal(got, approved) {
				t.Fatalf("incorrect review %#v", got)
			}
			got[0].Key = "mutated"
			if !slices.Equal(review.Artifacts(), approved) {
				t.Fatal("review returned a mutable alias")
			}
			if test == "expired-approval" {
				review.expires = time.Now().Add(-time.Hour)
			}
			signs := 0
			sign := func(text string) (string, error) {
				signs++
				if text != challenge {
					t.Fatal("incorrect signed bytes")
				}
				if test == "cancel" {
					return "", context.Canceled
				}
				return "signed", nil
			}
			result, err := review.Register(ctx, sign)
			switch test {
			case "batch", "single-checksum":
				if err != nil || len(result) != len(releases) || signs != 1 {
					t.Fatalf("registration failed %v", err)
				}
				if _, err := review.Register(ctx, sign); err == nil || signs != 1 {
					t.Fatal("replayed registration")
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatal("ignored cancellation")
				}
			case "expired-approval":
				if err == nil || signs != 0 {
					t.Fatal("signed expired review")
				}
			default:
				if err == nil || result != nil || signs != 1 {
					t.Fatalf("accepted incorrect registration: %v", err)
				}
			}
		})
	}
}

func TestValidateStoredVersion(t *testing.T) {
	for _, s := range []string{"1", "v1.2.3-beta+4", "GT_L", strings.Repeat("x", 80)} {
		if err := ValidateStoredVersion(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	for _, s := range []string{"", "..", "-bad", "v2..1", "a.", "v3/bad", "v1\n2", strings.Repeat("x", 81)} {
		if err := ValidateStoredVersion(s); err == nil {
			t.Errorf("accepted version %q", s)
		}
	}
}

func TestStoredSelectionFailsLocally(t *testing.T) {
	inv, files := storedFixture()
	for _, change := range []func(*ReleaseInventory){
		func(in *ReleaseInventory) { in.InventoryToken = "" },
		func(in *ReleaseInventory) { in.InventoryToken = strings.Repeat("A", 64) },
		func(in *ReleaseInventory) { in.Truncated = true },
		func(in *ReleaseInventory) { in.StorageUnavailable = true },
		func(in *ReleaseInventory) { in.Objects = nil },
	} {
		bad := inv
		change(&bad)
		if _, err := selectionTargets(bad, files); !errors.Is(err, errStoredRefresh) {
			t.Fatalf("refresh not requested: %v", err)
		}
	}
	for _, bad := range [][]StoredSelection{nil, make([]StoredSelection, 65), {files[0], files[0]}} {
		if _, err := selectionTargets(inv, bad); err == nil {
			t.Fatal("accepted invalid count or duplicate")
		}
	}
	for _, change := range []func(*StoredSelection){
		func(f *StoredSelection) { f.Size++ },
		func(f *StoredSelection) { f.Kind = "system" },
		func(f *StoredSelection) { f.Kind = "demo" },
		func(f *StoredSelection) { f.Kind = "example" },
		func(f *StoredSelection) { f.Version = "3" },
		func(f *StoredSelection) { f.Version = "../bad" },
		func(f *StoredSelection) { f.Key = "systems/Core/v1/Lab.zip" },
	} {
		bad := slices.Clone(files)
		change(&bad[0])
		if _, err := selectionTargets(inv, bad); err == nil {
			t.Fatal("accepted mismatched selected object or sidecar")
		}
	}
}
