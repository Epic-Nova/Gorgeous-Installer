package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// StoredSelection identifies an exact item from an authorized public inventory.
type StoredSelection struct {
	Key     string `json:"key"`
	Size    int64  `json:"size"`
	Kind    string `json:"kind"`
	Version string `json:"version"`
}

type storedVersion struct {
	plugin, kind, version string
}

type storedGroup struct {
	files   map[string]StoredArtifact
	current bool
}

// StoredReview binds the approval to the reviewed bytes and version groups.
// The UI receives copies of the artifacts, never the inventory credential.
type StoredReview struct {
	id, challenge string
	expires       time.Time
	files         []StoredArtifact
	groups        map[storedVersion]*storedGroup
	submitted     atomic.Bool
}

var storedDigest = regexp.MustCompile("^[0-9a-f]{64}$")
var errStoredRefresh = errors.New("refresh the inventory to register files from S3")

// Artifacts returns a copy in the same order as the selection.
func (r *StoredReview) Artifacts() []StoredArtifact {
	if r == nil {
		return nil
	}
	return slices.Clone(r.files)
}

func postStored(ctx context.Context, route string, input, output any) error {
	err := postPublisherRequest(ctx, "releases/"+route, input, output, 2*time.Minute)
	var response *publisherResponseError
	if errors.As(err, &response) {
		switch response.status {
		case http.StatusForbidden:
			if route == "stored-challenge" {
				return errStoredRefresh
			}
			return errors.New("the approval expired or was rejected. Refresh the inventory and review the files again")
		case http.StatusConflict:
			return errors.New("S3 files changed, have no verified checksum or conflict with this version. Refresh the inventory and check the selection")
		case http.StatusServiceUnavailable:
			return errors.New("S3 verification is unavailable. Try again later")
		}
	}
	return err
}

// ValidateStoredVersion is shared by the review form and the submission check.
func ValidateStoredVersion(s string) error {
	if !validUploadID(s, 80) {
		return errors.New("enter 1 to 80 characters starting with a letter or digit. Use A-Z, a-z, 0-9, period, underscore, + or -. Avoid consecutive or trailing periods")
	}
	return nil
}

func selectionTargets(inv ReleaseInventory, files []StoredSelection) ([]storedVersion, error) {
	if inv.Truncated || inv.StorageUnavailable || !storedDigest.MatchString(inv.InventoryToken) {
		return nil, errStoredRefresh
	}
	if len(files) == 0 || len(files) > 64 {
		return nil, errors.New("select 1 to 64 public files including checksums")
	}
	objects := make(map[string]PublicReleaseObject, len(inv.Objects))
	for _, o := range inv.Objects {
		if _, ok := objects[o.Key]; ok {
			return nil, errStoredRefresh
		}
		objects[o.Key] = o
	}
	groups := make([]storedVersion, len(files))
	seen := map[string]bool{}
	pairs := map[string]storedVersion{}
	for i, file := range files {
		object, ok := objects[file.Key]
		if !ok || file.Size != object.Size {
			return nil, errStoredRefresh
		}
		target, err := object.Target()
		if err != nil || ReleaseScope(file.Kind) != "public-demo" {
			return nil, errors.New("select a valid public file and release type")
		}
		if err := ValidateStoredVersion(file.Version); err != nil {
			return nil, err
		}
		key, err := ReleaseUploadKey(ReleaseUpload{Scope: target.Scope, Kind: file.Kind, Plugin: target.Plugin}, target.Artifacts[0].Name)
		if err != nil || key != file.Key || seen[strings.ToLower(key)] {
			return nil, errors.New("duplicate file or incorrect S3 destination for the selected release type")
		}
		seen[strings.ToLower(key)] = true
		groups[i] = storedVersion{target.Plugin, file.Kind, canonicalReleaseVersion(file.Version)}
		payload := strings.TrimSuffix(strings.ToLower(key), ".sha256")
		if other, ok := pairs[payload]; ok && other != groups[i] {
			return nil, errors.New("a file and its checksum must use the same release type and version")
		}
		pairs[payload] = groups[i]
	}
	return groups, nil
}

// ReviewStored requests verified hashes for selected objects. No file transfer,
// registration, or publisher signature takes place during this step.
func ReviewStored(ctx context.Context, inventory ReleaseInventory, selected []StoredSelection) (*StoredReview, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	targets, err := selectionTargets(inventory, selected)
	if err != nil {
		return nil, err
	}
	files := slices.Clone(selected)
	request := map[string]any{"inventory_token": inventory.InventoryToken, "artifacts": files}
	var c struct {
		Success     bool
		ChallengeID string `json:"ChallengeId"`
		Challenge   string
		ExpiresIn   int
		Artifacts   []struct {
			StoredSelection
			SHA256 string `json:"Sha256"`
		}
	}
	if err := postStored(ctx, "stored-challenge", request, &c); err != nil {
		return nil, err
	}
	if !c.Success || !browseChallengeID.MatchString(c.ChallengeID) || c.ExpiresIn < 1 || c.ExpiresIn > 900 || len(c.Artifacts) != len(files) {
		return nil, errors.New("invalid stored registration challenge")
	}
	r := &StoredReview{id: c.ChallengeID, expires: time.Now().Add(time.Duration(c.ExpiresIn) * time.Second), groups: make(map[storedVersion]*storedGroup)}
	var expected strings.Builder
	fmt.Fprintf(&expected, "Gorgeous Stored Registration\nChallenge %s\nAction register-stored", r.id)
	for i, a := range c.Artifacts {
		group := targets[i]
		if a.Key != files[i].Key || a.Size != files[i].Size || a.Kind != group.kind || a.Version != group.version || !storedDigest.MatchString(a.SHA256) {
			return nil, errors.New("stored registration differs from the selected files or versions")
		}
		fmt.Fprintf(&expected, "\n%s %s %s %d %s", a.Kind, a.Version, a.SHA256, a.Size, a.Key)
		file := StoredArtifact{Name: path.Base(a.Key), Key: a.Key, Size: a.Size, SHA256: a.SHA256}
		r.files = append(r.files, file)
		if r.groups[group] == nil {
			r.groups[group] = &storedGroup{files: map[string]StoredArtifact{}}
		}
		r.groups[group].files[file.Key] = file
	}
	if c.Challenge != expected.String() {
		return nil, errors.New("signature request does not match the reviewed S3 registration")
	}
	r.challenge = c.Challenge
	// A batch adds to the chosen versions. Retain the previous files and
	// current flag so the response cannot silently replace or promote them.
	for _, release := range inventory.Releases {
		group := r.groups[storedVersion{release.Plugin, release.Kind, release.Version}]
		if group == nil {
			continue
		}
		group.current = release.Current
		for _, prior := range release.Artifacts {
			if next, ok := group.files[prior.Key]; ok && next != prior {
				return nil, errors.New("this version already contains a different file. Choose a new version")
			}
			group.files[prior.Key] = prior
		}
		if len(group.files) > 64 {
			return nil, errors.New("the combined version exceeds 64 files")
		}
	}
	return r, nil
}

// Register submits just the signed challenge after the user reviews the hashes.
func (r *StoredReview) Register(ctx context.Context, sign func(string) (string, error)) ([]StoredRelease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if sign == nil {
		return nil, errors.New("stored registration requires a publisher signer")
	}
	if r == nil || r.challenge == "" || !time.Now().Before(r.expires) || !r.submitted.CompareAndSwap(false, true) {
		return nil, errors.New("review the S3 selection again before registering")
	}
	signature, err := sign(r.challenge)
	if err != nil {
		r.submitted.Store(false)
		return nil, err
	}
	if signature == "" {
		r.submitted.Store(false)
		return nil, errors.New("empty publisher signature")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !time.Now().Before(r.expires) {
		return nil, errors.New("review the S3 selection again before registering")
	}
	var result struct {
		Success  bool
		Releases []StoredRelease
	}
	proof := map[string]string{"challenge_id": r.id, "signature": signature}
	if err := postStored(ctx, "stored-register", proof, &result); err != nil {
		return nil, err
	}
	if !result.Success || !r.matches(result.Releases) {
		return nil, errors.New("the registry did not confirm all reviewed files and versions. Refresh the inventory before retrying")
	}
	return result.Releases, nil
}

func (r *StoredReview) matches(releases []StoredRelease) bool {
	if len(releases) != len(r.groups) {
		return false
	}
	seen := make(map[storedVersion]bool)
	for _, release := range releases {
		version := storedVersion{release.Plugin, release.Kind, release.Version}
		group := r.groups[version]
		if group == nil || seen[version] || release.Scope != "public-demo" || release.PackID != "" || release.Current != group.current || len(release.Artifacts) != len(group.files) {
			return false
		}
		seen[version] = true
		keys := map[string]bool{}
		for _, file := range release.Artifacts {
			if expected, ok := group.files[file.Key]; !ok || file != expected || keys[file.Key] {
				return false
			}
			keys[file.Key] = true
		}
	}
	return true
}
