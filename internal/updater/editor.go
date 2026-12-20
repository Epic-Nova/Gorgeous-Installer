package updater

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/deltacache"
	"gorgeous-installer/internal/safepath"
)

var (
	ErrEditorArguments = errors.New("invalid editor update arguments")
	ErrEditorMetadata  = errors.New("invalid editor release metadata or signature")
)

const editorMetadataLimit = 64 << 10

func readEditorMetadata(r io.Reader, dst any) error {
	data, err := io.ReadAll(io.LimitReader(r, editorMetadataLimit+1))
	if err != nil {
		return errors.New("failed to read editor update metadata")
	}
	if len(data) > editorMetadataLimit || !utf8.Valid(data) || json.Unmarshal(data, dst) != nil {
		return ErrEditorMetadata
	}
	return nil
}

// An origin comes only from the editor configuration, never the download JSON.
func validEditorOrigin(origin string) bool {
	u, err := verifiedURL(origin)
	if err != nil || origin != "https://"+u.Host || strings.HasSuffix(origin, ":") {
		return false
	}
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		return err == nil && port != 0
	}
	return true
}

func verifyEditorIdentity(r *api.InstallerUpdateResponse, origin string) error {
	if _, err := verifiedURL(r.DownloadUrl); err != nil || strings.Contains(r.DownloadUrl, "#") || r.Format != "" || r.Delta != nil {
		return ErrEditorMetadata
	}
	// A catalog URL is signed verbatim. Opaque one-use tokens can only be
	// resolved on the configured API, with no additional path or query.
	if r.DownloadToken != r.DownloadUrl && (!safepath.PluginName(r.DownloadToken) || r.DownloadUrl != origin+"/api/v1/downloads/"+r.DownloadToken) {
		return ErrEditorMetadata
	}
	if VerifyReleaseSignature(r.DownloadToken, r.LatestVersion, r.ChecksumSha256, r.SignatureEd25519) != nil {
		return ErrEditorMetadata
	}
	return nil
}

func editorOutputDir(output string) (string, error) {
	output = filepath.FromSlash(output)
	if !filepath.IsAbs(output) || filepath.Clean(output) != output || filepath.Base(output) != "payload.zip" {
		return "", ErrEditorArguments
	}
	dir := filepath.Dir(output)
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return "", ErrEditorArguments
	}
	f, err := os.Open(dir)
	if err != nil {
		return "", ErrEditorArguments
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err != io.EOF {
		return "", ErrEditorArguments
	}
	return dir, nil
}

// PrepareEditorUpdate verifies a signed release, consumes its URL once and
// leaves only a validated payload.zip in Unreal's private staging directory.
// The caller supplies explicit network consent through the API transport.
func PrepareEditorUpdate(input io.Reader, progress io.Writer, output, plugin, origin string) error {
	if !safepath.PluginName(plugin) || !validEditorOrigin(origin) {
		return ErrEditorArguments
	}
	dir, err := editorOutputDir(output)
	if err != nil {
		return err
	}
	var release api.InstallerUpdateResponse
	if err := readEditorMetadata(input, &release); err != nil {
		return err
	}
	if err := verifyEditorIdentity(&release, origin); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, ".prepare-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	cache, _ := deltacache.Path("editor", plugin)
	target := filepath.Join(stage, "payload.zip")
	fmt.Fprintln(progress, "FETCH")
	if err := fetchEditorRelease(stage, cache, target, &release, progress); err != nil {
		return err
	}

	fmt.Fprintln(progress, "VERIFY")
	archive, err := zip.OpenReader(target)
	if err != nil {
		return err
	}
	if err := archive.Close(); err != nil || len(archive.File) == 0 {
		return errors.New("invalid editor update ZIP")
	}
	if err := publishEditorPayload(target, output, release.ChecksumSha256); err != nil {
		return err
	}
	if release.Delta == nil && cache != "" {
		_ = deltacache.Save(cache, target, release.ChecksumSha256)
	}
	fmt.Fprintln(progress, "READY")
	return nil
}

func fetchEditorRelease(stage, cache, target string, release *api.InstallerUpdateResponse, progress io.Writer) error {
	req, err := http.NewRequest(http.MethodGet, release.DownloadUrl, nil)
	if err != nil {
		return ErrEditorMetadata
	}
	req.Header.Set("X-Gorgeous-Delta", api.DeltaFormat)
	req.Header.Set("Accept", "application/json, application/zip")
	req.Header.Set("Accept-Encoding", "identity")
	client := *http.DefaultClient
	client.Timeout = 10 * time.Minute
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		// A full release can redirect once to storage. Never forward the
		// original signed URL or its one-use token as the HTTP referrer.
		if _, err := verifiedURL(next.URL.String()); err != nil || len(via) != 1 || next.URL.String() == release.DownloadUrl {
			return http.ErrUseLastResponse
		}
		next.Header.Del("Referer")
		next.Header.Del("X-Gorgeous-Delta")
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("editor update request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotAcceptable {
		return api.ErrInstallerUpgradeRequired
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("editor download: HTTP %d", resp.StatusCode)
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		return saveVerifiedResponse(target, resp, release.ChecksumSha256, 0, 0)
	}
	var manifest struct {
		Format         string
		Version        string
		ChecksumSha256 string
		Delta          *api.InstallerDelta
	}
	if err := readEditorMetadata(resp.Body, &manifest); err != nil {
		return err
	}
	if manifest.Version != release.LatestVersion || !strings.EqualFold(manifest.ChecksumSha256, release.ChecksumSha256) {
		return ErrEditorMetadata
	}
	release.Format, release.Delta = manifest.Format, manifest.Delta
	if validatePatchMetadata(release) != nil {
		return ErrEditorMetadata
	}
	fmt.Fprintln(progress, "PATCH")
	return patchUpdate(stage, cache, target, release)
}

// A hard link publishes the already verified file atomically without replacing
// an existing result. On filesystems without links, recheck an exclusive copy.
func publishEditorPayload(target, output, checksum string) error {
	if err := os.Link(target, output); err == nil || os.IsExist(err) {
		return err
	}
	f, err := os.Open(target)
	if err != nil {
		return err
	}
	defer f.Close()
	return saveVerifiedBody(output, f, checksum, 0, 0)
}
