package api

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
)

// ReleaseInventory keeps the version registry separate from the public bucket
// listing. A public key can belong to more than one historical registration.
type ReleaseInventory struct {
	Releases           []StoredRelease
	Objects            []PublicReleaseObject
	InventoryToken     string
	Truncated          bool
	StorageUnavailable bool
}

type PublicReleaseObject struct {
	Key          string
	Size         int64
	LastModified string
}

// Target infers only the public stream. A storage listing cannot tell us the
// version, checksum or example subtype of a registered file.
func (o PublicReleaseObject) Target() (StoredRelease, error) {
	parts := strings.Split(o.Key, "/")
	if len(parts) != 4 || parts[0] != "public" || o.Size < 1 || o.Size > 5_000_000_000 {
		return StoredRelease{}, errors.New("invalid public release object")
	}
	target := StoredRelease{Scope: "public-demo", Plugin: parts[2]}
	switch parts[1] {
	case "demos":
		target.Kind = "demo"
	case "examples":
		target.Kind = "example"
	case "plugins":
		target.Kind = "encrypted-plugin"
	default:
		return StoredRelease{}, errors.New("invalid public release folder")
	}
	name := parts[3]
	key, err := ReleaseUploadKey(ReleaseUpload{Scope: target.Scope, Kind: target.Kind, Plugin: target.Plugin}, name)
	if err != nil || key != o.Key {
		return StoredRelease{}, errors.New("unexpected public release destination")
	}
	target.Artifacts = []StoredArtifact{{Name: name, Key: o.Key, Size: o.Size}}
	return target, nil
}

func (inv ReleaseInventory) validate() error {
	if inv.InventoryToken != "" && (!storedDigest.MatchString(inv.InventoryToken) || inv.Truncated || inv.StorageUnavailable) {
		return errors.New("invalid release inventory token. Refresh the inventory")
	}
	if len(inv.Releases) > 500 || len(inv.Objects) > 1500 {
		return errors.New("release browser inventory exceeds the response limits")
	}
	files := 0
	for _, release := range inv.Releases {
		files += len(release.Artifacts)
		if files > 500 || !strings.HasPrefix(release.Version, "v") {
			return errors.New("invalid registered release inventory")
		}
		check := ReleaseAction{Action: "register", Scope: release.Scope, Kind: release.Kind, Plugin: release.Plugin, PackID: release.PackID, Version: release.Version}
		if len(check.Version) == 81 {
			check.Version = strings.TrimPrefix(check.Version, "v")
		}
		if check.canonicalPlugin() != release.Plugin || canonicalReleaseVersion(check.Version) != release.Version {
			return errors.New("noncanonical release browser target")
		}
		upload := check.Upload()
		for _, file := range release.Artifacts {
			key, err := ReleaseUploadKey(upload, file.Name)
			if err != nil || key != file.Key {
				return errors.New("unexpected registered release destination")
			}
			check.Artifacts = append(check.Artifacts, UploadArtifact{Name: file.Name, Size: file.Size, SHA256: file.SHA256})
		}
		if err := ValidateReleaseAction(check); err != nil {
			return err
		}
	}
	for _, obj := range inv.Objects {
		if _, err := obj.Target(); err != nil {
			return err
		}
		if _, err := time.Parse(time.RFC3339, obj.LastModified); err != nil {
			return errors.New("invalid public release modification time")
		}
	}
	return nil
}

var browseChallengeID = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`)

// BrowseReleases asks the publisher to sign exactly one read-only inventory
// challenge. The caller never sends an object key, filter or storage prefix.
func BrowseReleases(ctx context.Context, sign func(string) (string, error)) (ReleaseInventory, error) {
	if err := ctx.Err(); err != nil {
		return ReleaseInventory{}, err
	}
	if sign == nil {
		return ReleaseInventory{}, errors.New("release browser requires a publisher signer")
	}
	var challenge struct {
		Success     bool
		ChallengeID string `json:"ChallengeId"`
		Challenge   string
		ExpiresIn   int
	}
	if err := postReleaseRequest(ctx, "browse-challenge", struct{}{}, &challenge); err != nil {
		return ReleaseInventory{}, err
	}
	expected := "Gorgeous Release Browser\nChallenge " + challenge.ChallengeID + "\nAction browse\nScope registry-and-public"
	if !challenge.Success || !browseChallengeID.MatchString(challenge.ChallengeID) || challenge.ExpiresIn < 1 || challenge.Challenge != expected {
		return ReleaseInventory{}, errors.New("invalid release browser challenge")
	}
	if err := ctx.Err(); err != nil {
		return ReleaseInventory{}, err
	}
	signature, err := sign(challenge.Challenge)
	if err != nil {
		return ReleaseInventory{}, err
	}
	if signature == "" {
		return ReleaseInventory{}, errors.New("empty publisher signature")
	}
	var result struct {
		Success bool
		ReleaseInventory
	}
	proof := map[string]string{"challenge_id": challenge.ChallengeID, "signature": signature}
	if err := postReleaseRequest(ctx, "browse", proof, &result); err != nil {
		return ReleaseInventory{}, err
	}
	if !result.Success {
		return ReleaseInventory{}, errors.New("release browser request rejected")
	}
	if err := result.validate(); err != nil {
		return ReleaseInventory{}, err
	}
	return result.ReleaseInventory, nil
}
