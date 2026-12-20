package api

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ReleaseAction targets the version registry, separate from object delivery.
// Register adds or replaces metadata after storage has verified the payload.
// Delete retires that version, without removing shared or historical objects.
type ReleaseAction struct {
	Action    string           `json:"action"`
	Scope     string           `json:"scope"`
	Kind      string           `json:"kind"`
	Plugin    string           `json:"plugin"`
	PackID    string           `json:"pack_id,omitempty"`
	Version   string           `json:"version,omitempty"`
	Artifacts []UploadArtifact `json:"artifacts,omitempty"`
}

type StoredRelease struct {
	Scope, Plugin, Kind string
	PackID              string `json:"PackId"`
	Version             string
	Current             bool
	Artifacts           []StoredArtifact
}

type StoredArtifact struct {
	Name, Key string
	SHA256    string `json:"Sha256"`
	Size      int64
}

// ReleaseKinds supplies the same choices to the desktop and command line.
func ReleaseKinds(scope string) []string {
	switch scope {
	case "public-demo":
		return []string{"demo", "example", "encrypted-plugin", "content-example", "project-example", "game-feature-example"}
	case "system":
		return []string{"system", "content", "code", "hybrid", "plugin-update", "installer-source", "installer-binary"}
	case "integration-pack":
		return []string{"integration-pack"}
	default:
		return nil
	}
}

func ReleaseScope(kind string) string {
	for _, scope := range []string{"public-demo", "system", "integration-pack"} {
		if slices.Contains(ReleaseKinds(scope), kind) {
			return scope
		}
	}
	return ""
}

func canonicalReleaseVersion(version string) string {
	if version != "" && !strings.HasPrefix(version, "v") {
		return "v" + version
	}
	return version
}

func (in ReleaseAction) canonicalPlugin() string {
	if in.Scope == "public-demo" && strings.EqualFold(in.Plugin, "GorgeousLoadingscreens") {
		return "GorgeousLoadingscreens"
	}
	return in.Plugin
}

// Upload converts an inventory action into the corresponding storage destination.
// Public names are stable across versions. Private keys include the version.
func (in ReleaseAction) Upload() ReleaseUpload {
	request := ReleaseUpload{Scope: in.Scope, Plugin: in.canonicalPlugin(), PackID: in.PackID, Artifacts: in.Artifacts}
	if in.Scope == "public-demo" {
		request.Kind = in.Kind
	} else {
		request.Version = in.Version
	}
	return request
}

// CheckReleaseFiles is the local preview check shared by delivery and registry
// actions. Only actual ZIPs are opened. Sidecars are never treated as payloads.
func CheckReleaseFiles(in ReleaseAction) error {
	upload, err := in.Upload().prepareArtifacts()
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, a := range upload.Artifacts {
		name := strings.ToLower(a.Name)
		if seen[name] {
			return fmt.Errorf("duplicate destination %s", a.Name)
		}
		seen[name] = true
		if in.Scope != "public-demo" || strings.HasSuffix(name, ".sha256") {
			continue
		}
		if err := checkPublicZIP(a.Path, a.Kind == "encrypted-plugin"); err != nil {
			return err
		}
	}
	return nil
}

func ValidateReleaseAction(in ReleaseAction) error {
	if in.Scope == "" || ReleaseScope(in.Kind) != in.Scope {
		return fmt.Errorf("unsupported release kind %q for %q", in.Kind, in.Scope)
	}
	if !validUploadID(in.Plugin, 64) {
		return errors.New("invalid plugin identifier")
	}
	if in.Kind == "installer-source" && in.Plugin != "GorgeousInstaller-Source" {
		return errors.New("installer-source requires GorgeousInstaller-Source")
	}
	if in.Kind == "installer-binary" && in.Plugin != "GorgeousInstaller-Bin" {
		return errors.New("installer-binary requires GorgeousInstaller-Bin")
	}
	if in.Scope == "integration-pack" {
		if !validUploadID(in.PackID, 64) {
			return errors.New("a valid integration pack ID is required")
		}
	} else if in.PackID != "" {
		return errors.New("only integration packs accept a pack ID")
	}
	switch in.Action {
	case "list":
		if in.Version != "" {
			return errors.New("list does not take a version")
		}
	case "register", "promote", "delete":
		if !validUploadID(in.Version, 80) {
			return errors.New("a valid version is required")
		}
	default:
		return fmt.Errorf("unknown release action %q", in.Action)
	}
	if in.Action != "register" {
		if len(in.Artifacts) > 0 {
			return errors.New("only registration takes release artifacts")
		}
		return nil
	}
	if len(in.Artifacts) < 1 || len(in.Artifacts) > 64 {
		return errors.New("register 1 to 64 release files")
	}
	seen := map[string]bool{}
	for _, a := range in.Artifacts {
		if a.Kind != "" && (in.Scope != "public-demo" || a.Kind != in.Kind) {
			return fmt.Errorf("unexpected artifact kind for %s", a.Name)
		}
		name := strings.ToLower(a.Name)
		if seen[name] {
			return fmt.Errorf("duplicate destination %s", a.Name)
		}
		seen[name] = true
		if !validUploadName(a.Name) || a.Size < 1 || a.Size > 5_000_000_000 {
			return fmt.Errorf("invalid artifact %q", a.Name)
		}
		if _, err := hex.DecodeString(a.SHA256); err != nil || len(a.SHA256) != 64 || strings.ToLower(a.SHA256) != a.SHA256 {
			return fmt.Errorf("invalid SHA-256 for %s", a.Name)
		}
	}
	return nil
}

type managementChallenge struct {
	uploadChallenge
	Action string
}

func verifyManagementChallenge(in ReleaseAction, c managementChallenge) error {
	if !c.Success || !validUploadID(c.ChallengeID, 64) || c.Scope != in.Scope || c.Action != in.Action || len(c.Keys) != len(in.Artifacts) {
		return errors.New("invalid release management challenge")
	}
	version, pack := canonicalReleaseVersion(in.Version), in.PackID
	if version == "" {
		version = "-"
	}
	if pack == "" {
		pack = "-"
	}
	var expected strings.Builder
	fmt.Fprintf(&expected, "Gorgeous Release Management\nChallenge %s\nAction %s\nScope %s\nKind %s\nPlugin %s\nPack %s\nVersion %s",
		c.ChallengeID, in.Action, in.Scope, in.Kind, in.canonicalPlugin(), pack, version)
	for i, a := range in.Artifacts {
		key, err := ReleaseUploadKey(in.Upload(), a.Name)
		if err != nil {
			return err
		}
		if c.Keys[i] != key {
			return fmt.Errorf("incorrect release destination for %s", a.Name)
		}
		fmt.Fprintf(&expected, "\n%s %d %s", a.SHA256, a.Size, key)
	}
	if expected.String() != c.Challenge {
		return errors.New("release signature request differs from the approved action")
	}
	return nil
}

// ManageRelease checks the exact action, target and file identities before asking
// the interactive PIV signer. Listing also needs approval for private inventories.
func ManageRelease(ctx context.Context, in ReleaseAction, sign func(string) (string, error)) ([]StoredRelease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if sign == nil {
		return nil, errors.New("release management requires a publisher signer")
	}
	in.Artifacts = slices.Clone(in.Artifacts)
	if err := ValidateReleaseAction(in); err != nil {
		return nil, err
	}
	in.Plugin = in.canonicalPlugin()
	for i := range in.Artifacts {
		in.Artifacts[i].Kind = "" // Management takes only the release's top-level kind.
	}
	var c managementChallenge
	if err := postReleaseRequest(ctx, "manage-challenge", in, &c); err != nil {
		return nil, err
	}
	if err := verifyManagementChallenge(in, c); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	signature, err := sign(c.Challenge)
	if err != nil {
		return nil, err
	}
	if signature == "" {
		return nil, errors.New("empty publisher signature")
	}
	var result struct {
		Success  bool
		Releases []StoredRelease
	}
	proof := map[string]string{"challenge_id": c.ChallengeID, "signature": signature}
	if err := postReleaseRequest(ctx, "manage", proof, &result); err != nil {
		return nil, err
	}
	if !result.Success {
		return nil, errors.New("release management request rejected")
	}
	for _, record := range result.Releases {
		if record.Scope != in.Scope || record.Kind != in.Kind || record.Plugin != in.Plugin || record.PackID != in.PackID ||
			!validUploadID(record.Version, 81) || !strings.HasPrefix(record.Version, "v") {
			return nil, errors.New("registry returned a different release target")
		}
		check := in
		check.Version = record.Version
		if len(check.Version) == 81 {
			check.Version = strings.TrimPrefix(check.Version, "v")
		}
		for _, a := range record.Artifacts {
			expected, err := ReleaseUploadKey(check.Upload(), a.Name)
			if err != nil || expected != a.Key {
				return nil, errors.New("registry returned a different storage key")
			}
		}
	}
	return result.Releases, nil
}
