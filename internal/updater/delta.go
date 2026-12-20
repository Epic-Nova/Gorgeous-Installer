package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gorgeous-installer/internal/api"
	"gorgeous-installer/internal/delta"
	"gorgeous-installer/internal/deltacache"
)

// fetchUpdate runs only after verification of the signed release identity. Cache
// the full anchor, never the reconstructed target. All later patches in the
// same series reference that anchor, even when the user skipped versions.
func fetchUpdate(stage, channel string, release *api.InstallerUpdateResponse) (string, error) {
	cache, cacheErr := deltacache.Path("updater", channel)
	target := filepath.Join(stage, "payload.zip")
	if release.Format != "" || release.Delta != nil {
		if err := patchUpdate(stage, cache, target, release); err != nil {
			return "", fmt.Errorf("apply installer patch: %w", err)
		}
		return target, nil
	}

	// Only releases explicitly published as full ZIPs have a downloadable ZIP.
	if err := fetchVerified(target, release.DownloadUrl, release.ChecksumSha256, 0, 0); err != nil {
		return "", fmt.Errorf("download full update: %w", err)
	}
	if cacheErr == nil {
		_ = deltacache.Save(cache, target, release.ChecksumSha256)
	}
	return target, nil
}

func validatePatchMetadata(release *api.InstallerUpdateResponse) error {
	if release == nil || release.Format != api.DeltaFormat || release.Delta == nil {
		return errors.New("missing or unsupported update patch format")
	}
	d := release.Delta
	if d.BaseUrl == d.PatchUrl || d.BaseUrl == release.DownloadUrl || d.PatchUrl == release.DownloadUrl {
		return errors.New("invalid update patch locations")
	}
	if d.TargetSize < 1 || d.TargetSize > delta.MaxFileSize ||
		d.PatchSize < 77 || d.PatchSize > delta.MaxFileSize || d.PatchSize*10 >= d.TargetSize*9 {
		return fmt.Errorf("invalid update delta metadata")
	}
	if _, err := verifiedURL(d.BaseUrl); err != nil {
		return err
	}
	if _, err := verifiedURL(d.PatchUrl); err != nil {
		return err
	}
	// Both signatures must be valid even when we already have the base.
	if err := VerifyReleaseSignature(d.BaseUrl, release.LatestVersion, d.BaseSha256, d.BaseSignatureEd25519); err != nil {
		return fmt.Errorf("verify update base: %w", err)
	}
	if err := VerifyReleaseSignature(d.PatchUrl, release.LatestVersion, d.PatchSha256, d.SignatureEd25519); err != nil {
		return fmt.Errorf("verify update patch: %w", err)
	}
	return nil
}

func patchUpdate(stage, cache, target string, release *api.InstallerUpdateResponse) error {
	if err := validatePatchMetadata(release); err != nil {
		return err
	}
	d := release.Delta
	base := cache
	if cache == "" || deltacache.Verify(cache, d.BaseSha256) != nil {
		base = filepath.Join(stage, "base.zip")
		if err := fetchVerified(base, d.BaseUrl, d.BaseSha256, 0, delta.MaxFileSize); err != nil {
			return err
		}
	}
	patch := filepath.Join(stage, "payload.gtd")
	if err := fetchVerified(patch, d.PatchUrl, d.PatchSha256, d.PatchSize, d.PatchSize); err != nil {
		return err
	}
	if err := delta.Apply(base, patch, target, d.BaseSha256, release.ChecksumSha256, d.TargetSize); err != nil {
		return err
	}
	if cache != "" && base != cache {
		_ = deltacache.Save(cache, base, d.BaseSha256)
	}
	return nil
}

func verifiedURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("invalid update HTTPS URL")
	}
	return u, nil
}

// fetchVerified preserves the installer's HTTPS and network consent transport.
// An exclusive file in the private staging directory is discarded on any error.
func fetchVerified(path, rawURL, checksum string, size, limit int64) error {
	u, err := verifiedURL(rawURL)
	if err != nil {
		return err
	}
	client := *http.DefaultClient
	client.Timeout = 10 * time.Minute
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Get(rawURL)
	if err != nil {
		// Never expose a signed query string in a diagnostic or log.
		return fmt.Errorf("update download failed for %s", u.Hostname())
	}
	defer resp.Body.Close()
	return saveVerifiedResponse(path, resp, checksum, size, limit)
}

// The caller owns the response. Persist only a complete verified download.
func saveVerifiedResponse(path string, resp *http.Response, checksum string, size, limit int64) error {
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("update download: HTTP %d", resp.StatusCode)
	}
	if limit > 0 && resp.ContentLength > limit {
		return fmt.Errorf("update exceeds size limit")
	}
	return saveVerifiedBody(path, resp.Body, checksum, size, limit)
}

func saveVerifiedBody(path string, body io.Reader, checksum string, size, limit int64) (err error) {
	if limit > 0 {
		body = io.LimitReader(body, limit+1)
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, h), body)
	if err := errors.Join(copyErr, out.Close()); err != nil {
		return err
	}
	if (limit > 0 && n > limit) || (size > 0 && n != size) {
		return fmt.Errorf("update size mismatch")
	}
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), checksum) {
		return fmt.Errorf("update SHA-256 mismatch")
	}
	return nil
}
