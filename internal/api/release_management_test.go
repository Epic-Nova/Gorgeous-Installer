package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Use the same signed text layout as the release API, independently of the
// client builder. A substituted kind or scope must not reach the PIV signer.
func managementTarget(scope, kind, action string) (ReleaseAction, string) {
	in := ReleaseAction{Action: action, Scope: scope, Kind: kind, Plugin: "Core", Version: "2"}
	switch kind {
	case "installer-source":
		in.Plugin = "GorgeousInstaller-Source"
	case "installer-binary":
		in.Plugin = "GorgeousInstaller-Bin"
	case "integration-pack":
		in.PackID = "Bridge"
	}
	prefix := "systems/" + in.Plugin + "/v2/"
	if scope == "public-demo" {
		in.Plugin = "GorgeousLoadingScreens"
		folder := "examples"
		switch kind {
		case "demo":
			folder = "demos"
		case "encrypted-plugin":
			folder = "plugins"
		}
		prefix = "public/" + folder + "/GorgeousLoadingscreens/"
	}
	if scope == "integration-pack" {
		prefix = "integration-packs/Core/Bridge/v2/"
	}
	if action == "list" {
		in.Version = ""
	}
	if action == "register" {
		in.Artifacts = []UploadArtifact{{Name: "Release.zip", Path: "private-local-info", Size: 42, SHA256: strings.Repeat("a", 64)}}
		if scope == "public-demo" {
			in.Artifacts[0].Kind = kind
		}
	}
	return in, prefix + "Release.zip"
}

func localPublisherServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	previousURL, previousTransport := BaseURL, http.DefaultTransport
	BaseURL, http.DefaultTransport = server.URL, server.Client().Transport
	t.Cleanup(func() { server.Close(); BaseURL, http.DefaultTransport = previousURL, previousTransport })
	t.Setenv("GORGEOUS_ALLOW_NETWORK", "1")
	t.Setenv("GORGEOUS_OFFLINE", "")
}

func TestRegistryMatrix(t *testing.T) {
	count := 0
	for _, scope := range []string{"public-demo", "system", "integration-pack"} {
		for _, kind := range ReleaseKinds(scope) {
			if ReleaseScope(kind) != scope {
				t.Fatal(kind)
			}
			count++
			for _, action := range []string{"list", "register", "promote", "delete"} {
				t.Run(kind+"/"+action, func(t *testing.T) {
					in, key := managementTarget(scope, kind, action)
					plugin := in.Plugin
					if scope == "public-demo" {
						plugin = "GorgeousLoadingscreens"
					}
					version, pack := "v2", "-"
					if action == "list" {
						version = "-"
					}
					if scope == "integration-pack" {
						pack = "Bridge"
					}
					message := fmt.Sprintf("Gorgeous Release Management\nChallenge fixture-id\nAction %s\nScope %s\nKind %s\nPlugin %s\nPack %s\nVersion %s", action, scope, kind, plugin, pack, version)
					keys := []string{}
					if action == "register" {
						message += "\n" + strings.Repeat("a", 64) + " 42 " + key
						keys = append(keys, key)
					}
					localPublisherServer(t, func(w http.ResponseWriter, r *http.Request) {
						body, err := io.ReadAll(r.Body)
						if err != nil || r.Method != "POST" || strings.Contains(string(body), "private-local-info") {
							t.Error("wrong request")
						}
						out := json.NewEncoder(w)
						switch r.URL.Path {
						case "/releases/manage-challenge":
							var sent ReleaseAction
							if err := json.Unmarshal(body, &sent); err != nil || sent.Action != action || sent.Plugin != plugin || sent.Scope != scope || sent.Kind != kind || sent.PackID != in.PackID || sent.Version != in.Version || len(sent.Artifacts) != len(keys) || strings.Count(string(body), `"kind":`) != 1 {
								t.Errorf("wrong scope request: %s", body)
							}
							out.Encode(map[string]any{"Success": true, "ChallengeId": "fixture-id", "Challenge": message, "Keys": keys, "Scope": scope, "Action": action})
						case "/releases/manage":
							var proof map[string]string
							if err := json.Unmarshal(body, &proof); err != nil || proof["challenge_id"] != "fixture-id" || proof["signature"] != "signed" {
								t.Errorf("wrong proof: %s", body)
							}
							out.Encode(map[string]any{"Success": true, "Releases": []StoredRelease{{
								Plugin: plugin, Kind: kind, Scope: scope, PackID: in.PackID, Version: "v2", Current: true, Artifacts: []StoredArtifact{{Name: "Release.zip", Size: 42, SHA256: strings.Repeat("a", 64), Key: key}},
							}}})
						default:
							t.Errorf("unexpected request %s", r.URL.Path)
						}
					})
					signed := 0
					records, err := ManageRelease(context.Background(), in, func(text string) (string, error) {
						if text != message {
							t.Fatal("wrong signed bytes")
						}
						signed++
						return "signed", nil
					})
					if err != nil || signed != 1 || len(records) != 1 || records[0].Artifacts[0].Key != key || records[0].Kind != kind {
						t.Fatalf("registry mismatch: %#v %v", records, err)
					}
				})
			}
		}
	}
	if count != 14 {
		t.Fatalf("incomplete release matrix, %d types", count)
	}
}

func TestRegistryRefusesChangedOperation(t *testing.T) {
	in, _ := managementTarget("integration-pack", "integration-pack", "promote")
	localPublisherServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/releases/manage-challenge" {
			t.Error("sent a signature")
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"Success": true, "ChallengeId": "id", "Challenge": "Gorgeous Release Management\nChallenge id\nAction delete\nScope integration-pack\nKind integration-pack\nPlugin Core\nPack Bridge\nVersion v2", "Scope": in.Scope, "Action": "promote", "Keys": []string{}})
	})
	if _, err := ManageRelease(context.Background(), in, func(string) (string, error) { t.Fatal("signed unapproved action"); return "", nil }); err == nil {
		t.Fatal("tampered challenge accepted")
	}
	in.PackID = ""
	if err := ValidateReleaseAction(in); err == nil {
		t.Fatal("missing integration ID accepted")
	}
	in, _ = managementTarget("public-demo", "installer-source", "promote")
	if err := ValidateReleaseAction(in); err == nil {
		t.Fatal("invalid cross-scope action accepted")
	}
}

func TestLegacyReleaseGroupsAndSignedPromotion(t *testing.T) {
	for _, tc := range []struct {
		item SystemItem
		kind string
	}{
		{SystemItem{SourcePaths: []string{"Source"}}, "pack"},
		{SystemItem{ContentPaths: []string{"Content"}}, "pack"},
		{SystemItem{SourcePaths: []string{"Source"}, ContentPaths: []string{"Content"}}, "pack"},
		{SystemItem{IsCoreSystem: true}, "pack"},
		{SystemItem{SystemId: "Plugin"}, "plugin"},
		{SystemItem{SystemId: "GorgeousInstaller-Source", SourcePaths: []string{"cmd"}}, "installer"},
		{SystemItem{SystemId: "GorgeousInstaller-Bin"}, "installer"},
	} {
		s := tc.item
		if s.IsInstallerUpdate() != (tc.kind == "installer") || s.IsPackUpdate() != (tc.kind == "pack") || s.IsPluginUpdate() != (tc.kind == "plugin") {
			t.Fatalf("misclassified legacy release %#v", s)
		}
	}
	localPublisherServer(t, func(w http.ResponseWriter, r *http.Request) {
		var proof map[string]string
		if r.Method != "PATCH" || r.URL.Path != "/systems/Core/versions/v3/promote" || json.NewDecoder(r.Body).Decode(&proof) != nil || proof["signature"] != "approved" {
			t.Error("wrong promotion proof")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if err := PromoteSystemVersion("Core", "v3", ""); err == nil {
		t.Fatal("accepted unsigned promotion")
	}
	if err := PromoteSystemVersion("Core", "v3", "approved"); err != nil {
		t.Fatal(err)
	}
}
