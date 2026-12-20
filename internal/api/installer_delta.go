package api

// InstallerDelta describes a single binary patch. The full ZIP's URL and
// checksum remain independently signed in InstallerUpdateResponse.
type InstallerDelta struct {
	BaseSha256           string `json:"BaseSha256"`
	BaseUrl              string `json:"BaseUrl,omitempty"`
	BaseSignatureEd25519 string `json:"BaseSignatureEd25519,omitempty"`
	PatchSha256          string `json:"PatchSha256"`
	PatchSize            int64  `json:"PatchSize"`
	TargetSize           int64  `json:"TargetSize"`
	PatchUrl             string `json:"PatchUrl"`
	SignatureEd25519     string `json:"SignatureEd25519"`
}
