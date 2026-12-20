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

// fetchUpdate runs only after verification of the signed full release. Cache
// the full anchor, never the reconstructed target. All later patches in the
// same series reference that anchor, even when the user skipped versions.
func fetchUpdate(stage, channel string, release *api.InstallerUpdateResponse) (string, error) {
	cache, cacheErr := deltacache.Path("updater", channel)
	target := filepath.Join(stage, "payload.zip")
	var patchErr error
	if release.Delta != nil && cacheErr == nil {
		patchErr = patchUpdate(stage, cache, target, release)
		if patchErr == nil {
			return target, nil
		}
	}

	// An unsupported, missing or broken patch cannot weaken the full ZIP checks.
	if err := fetchVerified(target, release.DownloadUrl, release.ChecksumSha256, 0, 0); err != nil {
		return "", errors.Join(patchErr, fmt.Errorf("download full update: %w", err))
	}
	if release.Delta == nil && cacheErr == nil {
		_ = deltacache.Save(cache, target, release.ChecksumSha256)
	}
	return target, nil
}

func patchUpdate(stage, cache, target string, release *api.InstallerUpdateResponse) error {
	d := release.Delta
	baseDigest, err := hex.DecodeString(d.BaseSha256)
	if err != nil || len(baseDigest) != sha256.Size || d.TargetSize < 1 || d.TargetSize > delta.MaxFileSize ||
		d.PatchSize < 77 || d.PatchSize > delta.MaxFileSize || d.PatchSize*10 >= d.TargetSize*9 {
		return fmt.Errorf("invalid update delta metadata")
	}
	if err := VerifyReleaseSignature(d.PatchUrl, release.LatestVersion, d.PatchSha256, d.SignatureEd25519); err != nil {
		return err
	}

	base := cache
	if err := deltacache.Verify(cache, d.BaseSha256); err != nil {
		// Cold start. Only an authenticated base for this release may be fetched.
		if err := VerifyReleaseSignature(d.BaseUrl, release.LatestVersion, d.BaseSha256, d.BaseSignatureEd25519); err != nil {
			return err
		}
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
	if base != cache {
		_ = deltacache.Save(cache, base, d.BaseSha256)
	}
	return nil
}

// fetchVerified preserves the installer's HTTPS and network consent transport.
// An exclusive file in the private staging directory is discarded on any error.
func fetchVerified(path, rawURL, checksum string, size, limit int64) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return fmt.Errorf("invalid update HTTPS URL")
	}
	client := *http.DefaultClient
	client.Timeout = 10 * time.Minute
	resp, err := client.Get(rawURL)
	if err != nil {
		// Never expose a signed query string in a diagnostic or log.
		return fmt.Errorf("update download failed for %s", u.Hostname())
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("update download: HTTP %d", resp.StatusCode)
	}
	var body io.Reader = resp.Body
	if limit > 0 {
		if resp.ContentLength > limit {
			return fmt.Errorf("update exceeds size limit")
		}
		body = io.LimitReader(body, limit+1)
	}
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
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
