package installer

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	bundle "gorgeous-installer"
	"gorgeous-installer/internal/config"
)

// SHAMismatch represents one file with a checksum mismatch.
type SHAMismatch struct {
	FilePath string
	Expected string
	Actual   string
}

// SHAValidationReport summarizes checksum validation results for one pack version.
type SHAValidationReport struct {
	Download     string
	PackVersion  string
	ManifestPath string
	TotalEntries int
	MatchedFiles int
	MissingFiles []string
	Mismatches   []SHAMismatch
}

// DownloadForSHA recognizes explicitly selected release sidecars. Configured
// manifests are always relative to the pack, regardless of their filename.
func DownloadForSHA(selected string) string {
	name := filepath.Base(selected)
	ext := filepath.Ext(name)
	switch strings.ToLower(ext) {
	case ".sha256", ".sha":
	default:
		return ""
	}
	name = strings.TrimSuffix(name, ext)
	lower := strings.ToLower(name)
	for _, suffix := range []string{".exe", ".zip", ".tar.gz", ".tgz", ".tar.xz", ".appimage"} {
		if strings.HasSuffix(lower, suffix) {
			return name
		}
	}
	if lower == "gorgeous-installer" || strings.HasPrefix(lower, "gorgeous-installer-") {
		return name
	}
	return ""
}

// ValidateSelectedSHA verifies one adjacent download, or a pack manifest.
// Never resolve an arbitrary filename supplied by checksum file contents.
func ValidateSelectedSHA(pack *config.PackVersion, selected string) (*SHAValidationReport, error) {
	name := DownloadForSHA(selected)
	if name == "" {
		return ValidatePackSHA(pack, selected)
	}
	data, err := os.ReadFile(selected)
	if err != nil {
		return nil, fmt.Errorf("read download checksum: %w", err)
	}
	line := strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff"))
	if len(line) < 64 || !isSHA256Hex(strings.ToLower(line[:64])) || strings.ContainsAny(line, "\r\n") {
		return nil, fmt.Errorf("expected a single SHA-256 checksum for %s", name)
	}
	if len(line) > 64 {
		listed := strings.TrimPrefix(strings.TrimLeft(line[64:], " \t"), "*")
		if (line[64] != ' ' && line[64] != '\t') || listed != name {
			return nil, fmt.Errorf("checksum must name the adjacent file %s", name)
		}
	}
	report := &SHAValidationReport{Download: name, ManifestPath: selected, TotalEntries: 1}
	target := filepath.Join(filepath.Dir(selected), name)
	info, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) {
		report.MissingFiles = []string{name}
		return report, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("expected a regular file next to the checksum: %s", name)
	}
	file, err := os.Open(target)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return nil, err
	}
	expected, actual := strings.ToLower(line[:64]), hex.EncodeToString(digest.Sum(nil))
	if expected == actual {
		report.MatchedFiles = 1
	} else {
		report.Mismatches = []SHAMismatch{{FilePath: name, Expected: expected, Actual: actual}}
	}
	return report, nil
}

// IsValid returns true when no missing or mismatching files were found.
func (r *SHAValidationReport) IsValid() bool {
	if r == nil {
		return false
	}

	return len(r.MissingFiles) == 0 && len(r.Mismatches) == 0 && r.MatchedFiles > 0 && r.MatchedFiles == r.TotalEntries
}

// ResolvePackSHAManifestPath locates a checksum manifest for the provided pack version.
func ResolvePackSHAManifestPath(packVersion *config.PackVersion) (string, bool) {
	if packVersion == nil {
		return "", false
	}

	if configured := strings.TrimSpace(packVersion.SHAFile); configured != "" {
		if shaAssetExists(configured) {
			return configured, true
		}

		return configured, false
	}

	root := normalizePackRoot(packVersion.Path)
	if root == "" {
		return "", false
	}

	candidates := []string{
		root + ".sha256",
		root + ".sha",
		path.Join(root, "sha256.txt"),
		path.Join(root, "manifest.sha256"),
	}

	for _, candidate := range candidates {
		if shaAssetExists(candidate) {
			return candidate, true
		}
	}

	return "", false
}

// ValidatePackSHA validates one pack version against a SHA checksum manifest.
func ValidatePackSHA(packVersion *config.PackVersion, manifestPath string) (*SHAValidationReport, error) {
	if packVersion == nil {
		return nil, fmt.Errorf("pack version is required")
	}

	packRoot := normalizePackRoot(packVersion.Path)
	if packRoot == "" {
		return nil, fmt.Errorf("pack path is empty")
	}

	resolvedManifest := strings.TrimSpace(manifestPath)
	if resolvedManifest == "" {
		var ok bool
		resolvedManifest, ok = ResolvePackSHAManifestPath(packVersion)
		if !ok || strings.TrimSpace(resolvedManifest) == "" {
			return nil, fmt.Errorf("no SHA manifest found for pack version %s", packVersion.Version)
		}
	}

	manifestData, err := readSHAData(resolvedManifest)
	if err != nil {
		return nil, fmt.Errorf("failed to read SHA manifest %s: %w", resolvedManifest, err)
	}

	entries, err := parseSHAManifestEntries(manifestData)
	if err != nil {
		return nil, fmt.Errorf("failed to parse SHA manifest %s: %w", resolvedManifest, err)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("SHA manifest %s contains no checksum entries", resolvedManifest)
	}

	report := &SHAValidationReport{
		PackVersion:  packVersion.Version,
		ManifestPath: resolvedManifest,
	}

	for _, entry := range entries {
		if isSHAControlFile(entry.FilePath) {
			continue
		}
		report.TotalEntries++

		data, readErr := readPackFileData(packRoot, entry.FilePath)
		if readErr != nil {
			if errors.Is(readErr, os.ErrNotExist) {
				report.MissingFiles = append(report.MissingFiles, entry.FilePath)
				continue
			}

			return nil, fmt.Errorf("failed to read pack file %s: %w", entry.FilePath, readErr)
		}

		hash := sha256.Sum256(data)
		actual := hex.EncodeToString(hash[:])
		if actual == entry.Expected {
			report.MatchedFiles++
			continue
		}

		report.Mismatches = append(report.Mismatches, SHAMismatch{
			FilePath: entry.FilePath,
			Expected: entry.Expected,
			Actual:   actual,
		})
	}

	sort.Strings(report.MissingFiles)
	sort.SliceStable(report.Mismatches, func(a, b int) bool {
		return report.Mismatches[a].FilePath < report.Mismatches[b].FilePath
	})

	return report, nil
}

type shaManifestEntry struct {
	Expected string
	FilePath string
}

func parseSHAManifestEntries(data []byte) ([]shaManifestEntry, error) {
	entries := make([]shaManifestEntry, 0)
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		entry, err := parseSHALine(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNo, err)
		}

		entries = append(entries, entry)
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return entries, nil
}

func parseSHALine(line string) (shaManifestEntry, error) {
	parts := strings.Fields(strings.TrimSpace(line))
	if len(parts) < 2 {
		return shaManifestEntry{}, fmt.Errorf("invalid SHA line format")
	}

	expected := strings.ToLower(strings.TrimSpace(parts[0]))
	if !isSHA256Hex(expected) {
		return shaManifestEntry{}, fmt.Errorf("invalid SHA256 hash %q", parts[0])
	}

	filePath := strings.Join(parts[1:], " ")
	filePath = strings.TrimSpace(strings.Trim(filePath, "\""))
	filePath = strings.TrimPrefix(filePath, "*")
	filePath = cleanRelativeFilePath(filePath)
	if filePath == "" {
		return shaManifestEntry{}, fmt.Errorf("invalid file path in SHA line")
	}

	return shaManifestEntry{Expected: expected, FilePath: filePath}, nil
}

func isSHA256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}

	for _, r := range value {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') {
			continue
		}
		return false
	}

	return true
}

func readSHAData(manifestPath string) ([]byte, error) {
	clean := strings.TrimSpace(manifestPath)
	if clean == "" {
		return nil, fmt.Errorf("manifest path is empty")
	}

	if filepath.IsAbs(clean) {
		return os.ReadFile(filepath.Clean(clean))
	}

	normalized := filepath.ToSlash(filepath.Clean(clean))
	normalized = strings.TrimPrefix(normalized, "./")

	if data, err := bundle.ReadFile(normalized); err == nil {
		return data, nil
	}

	return os.ReadFile(filepath.FromSlash(normalized))
}

func shaAssetExists(assetPath string) bool {
	clean := strings.TrimSpace(assetPath)
	if clean == "" {
		return false
	}

	if filepath.IsAbs(clean) {
		info, err := os.Stat(filepath.Clean(clean))
		return err == nil && !info.IsDir()
	}

	normalized := filepath.ToSlash(filepath.Clean(clean))
	normalized = strings.TrimPrefix(normalized, "./")

	if info, err := bundle.Stat(normalized); err == nil && !info.IsDir() {
		return true
	}

	if info, err := os.Stat(filepath.FromSlash(normalized)); err == nil && !info.IsDir() {
		return true
	}

	return false
}

func isSHAControlFile(filePath string) bool {
	clean := strings.ToLower(path.Base(filepath.ToSlash(strings.TrimSpace(filePath))))
	if clean == "" {
		return false
	}

	if strings.HasSuffix(clean, ".sha") || strings.HasSuffix(clean, ".sha256") || strings.HasSuffix(clean, ".sha512") {
		return true
	}

	if clean == "sha256.txt" || clean == "checksums.txt" || clean == "manifest.sha256" {
		return true
	}

	return false
}
