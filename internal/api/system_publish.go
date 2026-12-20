package api

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gorgeous-installer/internal/delta"
	"gorgeous-installer/internal/deltacache"
)

type DeltaBase struct {
	Version        string `json:"Version"`
	ChecksumSHA256 string `json:"ChecksumSha256"`
}

type PublishDelta struct {
	BaseVersion string `json:"base_version"`
	BaseSHA256  string `json:"base_sha256"`
	PatchSHA256 string `json:"patch_sha256"`
	PatchSize   int64  `json:"patch_size"`
	TargetSize  int64  `json:"target_size"`
}

func publisherCachePath(systemID string) (string, error) {
	return deltacache.Path("publisher", BaseURL+"\x00"+systemID)
}

func uploadSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.2f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func buildPatch(ctx context.Context, cache, dir string, base *DeltaBase, target UploadArtifact) (UploadArtifact, os.FileInfo, error) {
	if err := deltacache.Verify(cache, base.ChecksumSHA256); err != nil {
		return UploadArtifact{}, nil, errors.New("no matching base in the local cache")
	}
	if err := ctx.Err(); err != nil {
		return UploadArtifact{}, nil, err
	}
	path := filepath.Join(dir, "payload.gtd")
	if err := delta.Create(cache, target.Path, path); err != nil {
		return UploadArtifact{}, nil, err
	}
	patch, info, err := inspectLocalFile(ctx, path)
	if err != nil {
		return UploadArtifact{}, nil, err
	}
	if patch.Size*10 >= target.Size*9 {
		return UploadArtifact{}, nil, errors.New("the patch would save 10% or less")
	}
	return patch, info, nil
}

// PublishSystem stages one upload. A missing, unsupported or inefficient
// delta can only fall back to a full ZIP before the challenge is consumed.
func PublishSystem(ctx context.Context, systemID string, request PublishRequest, payloadPath string, base *DeltaBase, report func(string, ...any)) (string, error) {
	if !validUploadID(systemID, 128) || !validUploadID(request.Version, 128) {
		return "", errors.New("invalid system ID or version")
	}
	if report == nil {
		report = func(string, ...any) {}
	}
	target, dataInfo, err := inspectLocalFile(ctx, payloadPath)
	if err != nil {
		return "", err
	}
	if request.Checksum != "" && !strings.EqualFold(request.Checksum, target.SHA256) {
		return "", errors.New("payload checksum mismatch")
	}
	request.Checksum = target.SHA256
	request.PayloadSize = target.Size
	request.Delta = nil
	data := target
	summary := "Full ZIP · " + uploadSize(target.Size)
	cache, cacheErr := publisherCachePath(systemID)
	if base != nil && base.Version != request.Version && validUploadID(base.Version, 128) && cacheErr == nil && target.Size <= delta.MaxFileSize {
		report("Comparing the new ZIP with %s…", base.Version)
		dir, err := os.MkdirTemp("", "gorgeous-delta-*")
		if err == nil {
			defer os.RemoveAll(dir)
			var patch UploadArtifact
			var info os.FileInfo
			patch, info, err = buildPatch(ctx, cache, dir, base, target)
			if err == nil {
				data, dataInfo = patch, info
				request.PayloadSize = 0
				request.Delta = &PublishDelta{
					BaseVersion: base.Version, BaseSHA256: strings.ToLower(base.ChecksumSHA256),
					PatchSHA256: patch.SHA256, PatchSize: patch.Size, TargetSize: target.Size,
				}
				summary = fmt.Sprintf("Patch from %s · %s of %s · %.1f%% saved", base.Version, uploadSize(data.Size), uploadSize(target.Size), 100*float64(target.Size-data.Size)/float64(target.Size))
			}
		}
		if err != nil && ctx.Err() == nil {
			report("Using the full ZIP because %v.", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	report("Upload selected · %s", summary)
	route := "systems/" + systemID + "/publish"
	var offer PublishResponse
	if err := postPublisherRequest(ctx, route, request, &offer, 30*time.Second); err != nil {
		return "", err
	}
	if !offer.Success || offer.UploadUrl == "" || (offer.SystemId != "" && offer.SystemId != systemID) || (offer.PublishedVersion != "" && offer.PublishedVersion != request.Version) {
		return "", errors.New("invalid system upload response")
	}
	grant := uploadGrant{Name: data.Name, UploadURL: offer.UploadUrl, Headers: offer.Headers}
	if request.Delta != nil {
		if offer.UploadMode != "delta" || offer.FinalizeToken == "" {
			return "", errors.New("server did not authorize a delta upload")
		}
	} else if (offer.UploadMode != "" && offer.UploadMode != "full") || offer.FinalizeToken != "" {
		return "", errors.New("unexpected upload mode for full ZIP")
	}
	if request.Delta == nil && len(offer.Headers) == 0 {
		// Older APIs issue only a presigned URL for a full ZIP.
		grant.Headers = map[string]string{"Content-Type": "application/zip"}
	} else if err := validateGrant(grant, data); err != nil {
		return "", err
	}
	if err := putReleaseFile(ctx, releaseClient(time.Hour), grant, data, dataInfo, nil); err != nil {
		return "", err
	}
	if request.Delta != nil {
		report("Verifying the reconstructed ZIP with the update service…")
		var result struct{ Success bool }
		if err := postPublisherRequest(ctx, route+"/finalize", map[string]string{"token": offer.FinalizeToken}, &result, time.Hour); err != nil {
			return "", fmt.Errorf("patch uploaded, publication unconfirmed: %w", err)
		}
		if !result.Success {
			return "", errors.New("server rejected the reconstructed update")
		}
	} else if target.Size <= delta.MaxFileSize {
		// Deltas must always reference a published full ZIP. Do not advance
		// this channel's cache after a patch or an unsuccessful upload.
		if cacheErr != nil || deltacache.Save(cache, target.Path, target.SHA256) != nil {
			report("Published, but the base ZIP could not be cached for the next update.")
		}
	}
	return summary, nil
}
