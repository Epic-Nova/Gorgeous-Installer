package api

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

var (
	BaseURL    = "https://" + apiHost + "/api/v1"
	IsOffline  = false
	httpClient = metadataClient(10 * time.Second)
)

// Downloads and S3 PUTs use the zero value and always require HTTPS.
type consentTransport struct{ metadata bool }

func (t consentTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if IsOffline || os.Getenv("GORGEOUS_OFFLINE") == "1" || os.Getenv("GORGEOUS_ALLOW_NETWORK") != "1" {
		return nil, fmt.Errorf("Gorgeous API access is disabled; enable it explicitly")
	}
	if req.URL.Scheme != "https" {
		return nil, fmt.Errorf("Gorgeous API requires HTTPS")
	}
	if t.metadata && LocalHTTPEnabled() {
		return localMetadataRoundTrip(req, net.DefaultResolver.LookupIPAddr, loopbackTransport)
	}
	return http.DefaultTransport.RoundTrip(req)
}
func init() {
	http.DefaultClient = &http.Client{Timeout: 30 * time.Second, Transport: consentTransport{}}
}

// GenerateSoftLicenseHash computes md5(BaseHash + Salt)
func GenerateSoftLicenseHash(baseHash, salt string) string {
	hasher := md5.New()
	hasher.Write([]byte(baseHash + salt))
	return hex.EncodeToString(hasher.Sum(nil))
}

type InstallerUpdateResponse struct {
	Format           string          `json:"Format,omitempty"`
	Delta            *InstallerDelta `json:"Delta,omitempty"`
	DownloadToken    string          `json:"DownloadToken"`
	SignatureEd25519 string          `json:"SignatureEd25519"`
	UpdateAvailable  bool            `json:"UpdateAvailable"`
	LatestVersion    string          `json:"LatestVersion"`
	DownloadUrl      string          `json:"DownloadUrl"`
	ReleaseNotes     string          `json:"ReleaseNotes"`
	ChecksumSha256   string          `json:"ChecksumSha256"`
}

func CheckInstallerUpdate(updateType string, currentVersion string) (*InstallerUpdateResponse, error) {
	query := url.Values{"type": {updateType}}
	if currentVersion != "" {
		query.Set("current_version", currentVersion)
	}
	req, err := http.NewRequest(http.MethodGet, BaseURL+"/installer/update-check?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Gorgeous-Delta", DeltaFormat)
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotAcceptable {
		return nil, ErrInstallerUpgradeRequired
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	var updateResp InstallerUpdateResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&updateResp); err != nil {
		return nil, err
	}
	if err := updateResp.validateFormat(); err != nil {
		return nil, err
	}
	return &updateResp, nil
}

type VerifyLicenseRequest struct {
	SystemId       string `json:"SystemId"`
	ModuleCoreHash string `json:"ModuleCoreHash"`
	Salt           string `json:"Salt"`
}

type VerifyLicenseResponse struct {
	IsValid        bool   `json:"IsValid"`
	MatchedVersion string `json:"MatchedVersion"`
	Message        string `json:"Message"`
}

func VerifyLicense(systemId, moduleCoreHash, salt string) (*VerifyLicenseResponse, error) {
	reqBody := VerifyLicenseRequest{
		SystemId:       systemId,
		ModuleCoreHash: moduleCoreHash,
		Salt:           salt,
	}
	jsonData, _ := json.Marshal(reqBody)

	req, err := http.NewRequest("POST", BaseURL+"/auth/verify-license", bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("verify-license failed with status %d", resp.StatusCode)
	}

	var verResp VerifyLicenseResponse
	if err := json.NewDecoder(resp.Body).Decode(&verResp); err != nil {
		return nil, err
	}

	return &verResp, nil
}

type PublishRequest struct {
	Version     string        `json:"version"`
	Changelog   string        `json:"changelog"`
	Signature   string        `json:"signature"`
	Checksum    string        `json:"checksum"`
	PayloadSize int64         `json:"payload_size,omitempty"`
	Delta       *PublishDelta `json:"delta,omitempty"`

	TargetPluginName   string   `json:"target_plugin_name,omitempty"`
	DisplayName        string   `json:"display_name,omitempty"`
	Description        string   `json:"description,omitempty"`
	IsCoreSystem       *bool    `json:"is_core_system,omitempty"`
	MinimumCoreVersion string   `json:"minimum_core_version,omitempty"`
	SourcePaths        []string `json:"source_paths,omitempty"`
	ContentPaths       []string `json:"content_paths,omitempty"`
}

type PublishResponse struct {
	Success          bool              `json:"Success"`
	SystemId         string            `json:"SystemId"`
	PublishedVersion string            `json:"PublishedVersion"`
	UploadUrl        string            `json:"UploadUrl"` // the pre-signed S3 url
	UploadMode       string            `json:"UploadMode"`
	Headers          map[string]string `json:"Headers"`
	FinalizeToken    string            `json:"FinalizeToken"`
	Message          string            `json:"Message"`
}

type ChallengeResponse struct {
	Success   bool       `json:"Success"`
	Error     string     `json:"Error"`
	Challenge string     `json:"Challenge"`
	ExpiresIn int        `json:"ExpiresIn"`
	DeltaBase *DeltaBase `json:"DeltaBase"`
}

var ErrSystemNotFound = errors.New("SystemNotFound")

func GetPublishChallenge(systemId string) (string, error) {
	resp, err := RequestPublishChallenge(context.Background(), systemId)
	return resp.Challenge, err
}

// RequestPublishChallenge also negotiates optional binary updates. A first
// registration still needs the challenge from the SystemNotFound response.
func RequestPublishChallenge(ctx context.Context, systemID string) (ChallengeResponse, error) {
	var result ChallengeResponse
	if !validUploadID(systemID, 128) {
		return result, errors.New("invalid system ID")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, BaseURL+"/systems/"+systemID+"/challenge", nil)
	if err != nil {
		return result, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return result, fmt.Errorf("failed to fetch challenge, status code %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return result, err
	}
	if result.Challenge == "" {
		return result, errors.New("missing publisher challenge")
	}
	if resp.StatusCode == http.StatusNotFound && result.Error == "SystemNotFound" {
		result.DeltaBase = nil
		return result, ErrSystemNotFound
	}
	if !result.Success || resp.StatusCode != http.StatusOK {
		return result, errors.New("API rejected challenge request")
	}
	return result, nil
}

type SystemRegistrationData struct {
	TargetPluginName   string
	DisplayName        string
	Description        string
	IsCoreSystem       bool
	MinimumCoreVersion string
	SourcePaths        []string
	ContentPaths       []string
}

func PromoteSystemVersion(systemId, version, signature string) error {
	if !validUploadID(systemId, 128) || !validUploadID(version, 128) || signature == "" {
		return errors.New("promotion requires a system, version and publisher signature")
	}
	body, err := json.Marshal(map[string]string{"signature": signature})
	if err != nil {
		return err
	}
	req, err := http.NewRequest("PATCH", fmt.Sprintf("%s/systems/%s/versions/%s/promote", BaseURL, systemId, version), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := metadataClient(30 * time.Second).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("promote failed: %d", resp.StatusCode)
	}
	return nil
}

type SystemVersionItem struct {
	DownloadToken    string `json:"DownloadToken"`
	ChecksumSha256   string `json:"ChecksumSha256"`
	SignatureEd25519 string `json:"SignatureEd25519"`
	Version          string `json:"Version"`
	IsMasterUpdate   bool   `json:"IsMasterUpdate"`
}

type SystemItem struct {
	DownloadToken      string              `json:"DownloadToken"`
	ChecksumSha256     string              `json:"ChecksumSha256"`
	SignatureEd25519   string              `json:"SignatureEd25519"`
	SystemId           string              `json:"SystemId"`
	TargetPluginName   string              `json:"TargetPluginName"`
	DisplayName        string              `json:"DisplayName"`
	Description        string              `json:"Description"`
	Version            string              `json:"Version"`
	MetadataVersion    string              `json:"MetadataVersion"`
	ChangelogUrl       string              `json:"ChangelogUrl"`
	DownloadUrl        string              `json:"DownloadUrl"`
	SourcePaths        []string            `json:"SourcePaths"`
	ContentPaths       []string            `json:"ContentPaths"`
	Versions           []SystemVersionItem `json:"Versions"`
	IsCoreSystem       bool                `json:"bIsCoreSystem"`
	MinimumCoreVersion string              `json:"MinimumCoreVersion"`
}

// LatestMetadataVersion is the edit target, even when an older release is promoted.
func (s SystemItem) LatestMetadataVersion() string {
	if s.MetadataVersion != "" {
		return s.MetadataVersion
	}
	return s.Version
}

func (s *SystemItem) IsPackUpdate() bool {
	return !s.IsInstallerUpdate() && (s.IsCoreSystem || len(s.SourcePaths) > 0 || len(s.ContentPaths) > 0)
}

func (s *SystemItem) IsInstallerUpdate() bool {
	return strings.HasPrefix(s.SystemId, "GorgeousInstaller")
}

func (s *SystemItem) IsPluginUpdate() bool {
	return !s.IsInstallerUpdate() && !s.IsPackUpdate()
}

type SystemsResponse struct {
	OfflineSystemCache []SystemItem `json:"OfflineSystemCache"`
}

func GetSystems() ([]SystemItem, error) {
	req, err := http.NewRequest("GET", BaseURL+"/systems", nil)
	if err != nil {
		return nil, err
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("API error: status code %d", resp.StatusCode)
	}

	var sysResp SystemsResponse
	if err := json.NewDecoder(resp.Body).Decode(&sysResp); err != nil {
		return nil, err
	}

	return sysResp.OfflineSystemCache, nil
}

func GetAllSystems() ([]SystemItem, error) {
	req, err := http.NewRequest("GET", BaseURL+"/systems/all", nil)
	if err != nil {
		return nil, err
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("API error: status code %d", resp.StatusCode)
	}

	var sysResp SystemsResponse
	if err := json.NewDecoder(resp.Body).Decode(&sysResp); err != nil {
		return nil, err
	}

	return sysResp.OfflineSystemCache, nil
}

// SystemMetadataPatch only sends fields the publisher changed. For paths,
// omitzero leaves nil out of the request but preserves [] as an explicit clear.
type SystemMetadataPatch struct {
	MetadataVersion    string   `json:"metadata_version"`
	TargetPluginName   *string  `json:"target_plugin_name,omitempty"`
	DisplayName        *string  `json:"display_name,omitempty"`
	Description        *string  `json:"description,omitempty"`
	MinimumCoreVersion *string  `json:"minimum_core_version,omitempty"`
	SourcePaths        []string `json:"source_paths,omitzero"`
	ContentPaths       []string `json:"content_paths,omitzero"`
	IsCoreSystem       *bool    `json:"is_core_system,omitempty"`
}

func (p SystemMetadataPatch) Empty() bool {
	return p.TargetPluginName == nil && p.DisplayName == nil && p.Description == nil &&
		p.MinimumCoreVersion == nil && p.SourcePaths == nil && p.ContentPaths == nil && p.IsCoreSystem == nil
}

var ErrSystemMetadataChanged = errors.New("a newer version is available. Reload the update service and edit the latest version")

func PatchSystem(ctx context.Context, systemID, signature string, patch SystemMetadataPatch) error {
	if patch.Empty() || strings.TrimSpace(patch.MetadataVersion) == "" {
		return errors.New("editing system details requires a version and at least one change")
	}
	if patch.DisplayName != nil && strings.TrimSpace(*patch.DisplayName) == "" ||
		patch.TargetPluginName != nil && strings.TrimSpace(*patch.TargetPluginName) == "" {
		return errors.New("display name and target plugin name cannot be cleared")
	}
	return mutateSystem(ctx, http.MethodPatch, systemID, "", signature, &patch)
}

func DeleteSystem(ctx context.Context, systemID, signature string) error {
	return mutateSystem(ctx, http.MethodDelete, systemID, "", signature, nil)
}

func DeleteSystemVersion(ctx context.Context, systemID, version, signature string) error {
	if !validUploadID(version, 128) {
		return errors.New("invalid system version")
	}
	return mutateSystem(ctx, http.MethodDelete, systemID, "/versions/"+version, signature, nil)
}

func mutateSystem(ctx context.Context, method, systemID, suffix, signature string, patch *SystemMetadataPatch) error {
	if !validUploadID(systemID, 128) || strings.TrimSpace(signature) == "" {
		return errors.New("a system ID and publisher signature are required")
	}
	body, err := json.Marshal(struct {
		Signature string `json:"signature"`
		*SystemMetadataPatch
	}{signature, patch})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, BaseURL+"/systems/"+systemID+suffix, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusConflict && method == http.MethodPatch {
		return ErrSystemMetadataChanged
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("update service rejected %s (HTTP %d)", method, resp.StatusCode)
	}
	return nil
}
