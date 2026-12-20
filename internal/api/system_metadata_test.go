package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"testing"
)

func TestSystemMetadataPatchPreservesOmittedValues(t *testing.T) {
	localPublisherServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /systems/all":
			io.WriteString(w, `{"OfflineSystemCache":[{"SystemId":"Core","Version":"current","MetadataVersion":"latest","bIsCoreSystem":true,"MinimumCoreVersion":"1.0","SourcePaths":["A"]}]}`)
			return
		case "PATCH /systems/Core":
			if r.Header.Get("Content-Type") != "application/json" {
				t.Error("missing JSON content type")
			}
			var got map[string]any
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Error(err)
			}
			want := map[string]any{"signature": "proof", "metadata_version": "latest"}
			if _, changed := got["display_name"]; changed {
				want["display_name"] = "Example"
			} else {
				want["description"], want["minimum_core_version"] = "", ""
				want["source_paths"], want["is_core_system"] = []any{}, false
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %#v, want %#v", got, want)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	})
	systems, err := GetAllSystems()
	if err != nil || len(systems) != 1 {
		t.Fatalf("systems %v, error %v", systems, err)
	}
	s := systems[0]
	if !s.IsCoreSystem || s.MinimumCoreVersion != "1.0" || s.LatestMetadataVersion() != "latest" {
		t.Fatalf("incorrect system details %+v", s)
	}

	name, empty, core := "Example", "", false
	for _, patch := range []SystemMetadataPatch{
		{MetadataVersion: s.LatestMetadataVersion(), DisplayName: &name},
		{MetadataVersion: s.LatestMetadataVersion(), Description: &empty, MinimumCoreVersion: &empty, SourcePaths: []string{}, IsCoreSystem: &core},
	} {
		if err := PatchSystem(t.Context(), s.SystemId, "proof", patch); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSystemMutationConflictAndDeleteScope(t *testing.T) {
	localPublisherServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "PATCH /systems/Example":
			w.WriteHeader(http.StatusConflict)
		case "DELETE /systems/Example", "DELETE /systems/Example/versions/v3":
			data, err := io.ReadAll(r.Body)
			if err != nil || string(data) != `{"signature":"proof"}` {
				t.Errorf("unexpected delete body %q, err=%v", data, err)
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	})
	name := "Example"
	p := SystemMetadataPatch{MetadataVersion: "v2", DisplayName: &name}
	if err := PatchSystem(t.Context(), "Example", "proof", p); !errors.Is(err, ErrSystemMetadataChanged) {
		t.Fatalf("expected a reload hint, got %v", err)
	}
	if err := DeleteSystemVersion(t.Context(), "Example", "v3", "proof"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteSystem(t.Context(), "Example", "proof"); err != nil {
		t.Fatal(err)
	}
}

func TestSystemMutationRejectsInvalidOrRevokedRequests(t *testing.T) {
	localPublisherServer(t, func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected request")
	})
	empty, name := "  ", "Renamed"
	for _, p := range []SystemMetadataPatch{
		{MetadataVersion: "v1"},
		{DisplayName: &name},
		{MetadataVersion: "v1", DisplayName: &empty},
		{MetadataVersion: "v1", TargetPluginName: &empty},
	} {
		if err := PatchSystem(t.Context(), "Example", "proof", p); err == nil {
			t.Fatalf("accepted invalid request %+v", p)
		}
	}
	if DeleteSystemVersion(t.Context(), "Example", "", "proof") == nil || DeleteSystem(t.Context(), "../Example", "proof") == nil || DeleteSystem(t.Context(), "Example", "") == nil {
		t.Fatal("accepted invalid delete scope or signature")
	}
	ctx, revoke := context.WithCancel(t.Context())
	revoke()
	for _, err := range []error{
		PatchSystem(ctx, "Example", "proof", SystemMetadataPatch{MetadataVersion: "v2", DisplayName: &name}),
		DeleteSystemVersion(ctx, "Example", "v3", "proof"),
		DeleteSystem(ctx, "Example", "proof"),
	} {
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	}
}
