package api

import (
	"errors"
	"net/url"
	"strings"
)

const DeltaFormat = "GTD1"

var ErrInstallerUpgradeRequired = errors.New("this update requires a newer Gorgeous Installer. Install the latest release manually")

// InstallerDelta contains the two signed downloads. For a patch release the
// top-level URL identifies the release and signs its reconstructed ZIP digest.
type InstallerDelta struct {
	BaseSha256           string `json:"BaseSha256"`
	BaseUrl              string `json:"BaseUrl"`
	BaseSignatureEd25519 string `json:"BaseSignatureEd25519"`
	PatchSha256          string `json:"PatchSha256"`
	PatchSize            int64  `json:"PatchSize"`
	TargetSize           int64  `json:"TargetSize"`
	PatchUrl             string `json:"PatchUrl"`
	SignatureEd25519     string `json:"SignatureEd25519"`
}

func (r *InstallerUpdateResponse) validateFormat() error {
	identity, err := url.Parse(r.DownloadUrl)
	if err != nil {
		return errors.New("invalid installer release identity")
	}
	manifest := strings.HasSuffix(identity.Path, "/delta.json")
	switch r.Format {
	case "":
		if r.Delta != nil || manifest {
			return errors.New("missing installer patch format")
		}
	case DeltaFormat:
		if r.Delta == nil || !manifest {
			return errors.New("incomplete installer patch release")
		}
	default:
		return ErrInstallerUpgradeRequired
	}
	return nil
}
