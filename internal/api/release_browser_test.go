package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

const browserFixtureID = "95ee1502-2c56-4519-9bd0-01ed1a088ff4"
const browserFixtureText = "Gorgeous Release Browser\nChallenge " + browserFixtureID + "\nAction browse\nScope registry-and-public"

func TestBrowseReleasesOverLocalHTTPS(t *testing.T) {
	var records []StoredRelease
	for _, scope := range []string{"public-demo", "system", "integration-pack"} {
		for _, kind := range ReleaseKinds(scope) {
			action, key := managementTarget(scope, kind, "register")
			records = append(records, StoredRelease{Scope: scope, Kind: kind, Plugin: action.canonicalPlugin(), PackID: action.PackID, Version: "v2", Current: true, Artifacts: []StoredArtifact{{Name: "Release.zip", Key: key, Size: 42, SHA256: strings.Repeat("b", 64)}}})
		}
	}
	for _, mode := range []string{"registry-only", "truncated", "with-public-objects"} {
		t.Run(mode, func(t *testing.T) {
			unavailable, truncated := mode == "registry-only", mode == "truncated"
			var token string
			if !unavailable && !truncated {
				token = strings.Repeat("c", 64)
			}
			objects := []PublicReleaseObject{}
			if !unavailable {
				for _, key := range []string{"public/demos/Core/Preview.tar.gz", "public/examples/Core/Lab.exe.sha256", "public/plugins/Core/Core.zip"} {
					objects = append(objects, PublicReleaseObject{Key: key, Size: 32, LastModified: "2026-04-04T10:06:55+00:00"})
				}
			}
			localPublisherServer(t, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || r.Method != http.MethodPost || r.URL.RawQuery != "" {
					t.Error("wrong browse request")
				}
				out := json.NewEncoder(w)
				switch r.URL.Path {
				case "/releases/browse-challenge":
					if string(body) != "{}" {
						t.Errorf("unexpected challenge fields %s", body)
					}
					out.Encode(map[string]any{"Success": true, "ChallengeId": browserFixtureID, "Challenge": browserFixtureText, "ExpiresIn": 120})
				case "/releases/browse":
					var proof map[string]string
					if err := json.Unmarshal(body, &proof); err != nil || len(proof) != 2 || proof["challenge_id"] != browserFixtureID || proof["signature"] != "signed" {
						t.Error("incorrect proof")
					}
					out.Encode(map[string]any{"Success": true, "Releases": records, "Objects": objects, "Truncated": truncated, "StorageUnavailable": unavailable, "InventoryToken": token})
				default:
					t.Error("unexpected browser route", r.URL.Path)
				}
			})
			signed := 0
			inv, err := BrowseReleases(context.Background(), func(text string) (string, error) {
				if text != browserFixtureText {
					t.Fatal("wrong signed text")
				}
				signed++
				return "signed", nil
			})
			if err != nil || signed != 1 || inv.Truncated != truncated || inv.StorageUnavailable != unavailable || inv.InventoryToken != token || len(inv.Releases) != 14 || len(inv.Objects) != len(objects) {
				t.Fatalf("invalid inventory or signature count: %v", err)
			}
			for i, obj := range inv.Objects {
				target, err := obj.Target()
				if err != nil || target.Kind != []string{"demo", "example", "encrypted-plugin"}[i] || target.Plugin != "Core" || target.Scope != "public-demo" || target.Version != "" || target.Current || len(target.Artifacts) != 1 {
					t.Fatalf("invalid object target %#v %v", target, err)
				}
				a := target.Artifacts[0]
				if a.SHA256 != "" || a.Key != obj.Key || a.Size != obj.Size || a.Name != strings.Split(obj.Key, "/")[3] {
					t.Fatal("invented or lost public object metadata")
				}
			}
		})
	}
}

func TestBrowserRejectsUnapprovedChallenge(t *testing.T) {
	for _, text := range []string{browserFixtureText + "\nAction delete", strings.Replace(browserFixtureText, "registry-and-public", "private", 1), strings.Replace(browserFixtureText, browserFixtureID, "bad-id", 1)} {
		id := browserFixtureID
		if strings.Contains(text, "bad-id") {
			id = "bad-id"
		}
		localPublisherServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/releases/browse-challenge" {
				t.Error("submitted proof for invalid challenge")
			}
			json.NewEncoder(w).Encode(map[string]any{"Success": true, "ChallengeId": id, "Challenge": text, "ExpiresIn": 120})
		})
		if _, err := BrowseReleases(context.Background(), func(string) (string, error) { t.Fatal("signed invalid challenge"); return "", nil }); err == nil {
			t.Fatal("accepted invalid challenge")
		}
	}
}

func TestBrowserRefusesInvalidTargetsAndSizes(t *testing.T) {
	for _, key := range []string{"systems/Core/v1/File.zip", "public/demos/../Demo.zip", "public/examples/Core/sub/Lab.zip", "public/plugins/Core/Lab.exe", "public/scripts/Core/Lab.zip", "public/demos/Core/Bad%20Name.zip", "public/examples/Core/Bad.zip?token=value", "public/demos/GorgeousLoadingScreens/Demo.zip"} {
		if _, err := (PublicReleaseObject{Key: key, Size: 1}).Target(); err == nil {
			t.Errorf("accepted %s", key)
		}
	}
	bad := StoredRelease{Scope: "public-demo", Kind: "example", Plugin: "Core", Version: "v1", Artifacts: []StoredArtifact{{Name: "Lab.zip", Key: "public/demos/Core/Lab.zip", Size: 1, SHA256: strings.Repeat("a", 64)}}}
	for _, inv := range []ReleaseInventory{
		{InventoryToken: "bad-token"},
		{Truncated: true, InventoryToken: strings.Repeat("a", 64)},
		{StorageUnavailable: true, InventoryToken: strings.Repeat("a", 64)},
		{Objects: make([]PublicReleaseObject, 1501)},
		{Releases: make([]StoredRelease, 501)},
		{Releases: []StoredRelease{bad}},
		{Objects: []PublicReleaseObject{{Key: "public/demos/Core/Demo.exe", Size: 1, LastModified: "unknown"}}},
		{Objects: []PublicReleaseObject{{Key: "public/examples/Core/Example.zip", Size: -1, LastModified: "2026-01-01T04:05:06Z"}}},
	} {
		if err := inv.validate(); err == nil {
			t.Error("accepted invalid browser inventory")
		}
	}
}
