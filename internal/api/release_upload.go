package api

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ReleaseUpload describes one scope. It contains neither publisher credentials
// nor object storage credentials. PIV signing stays with the calling UI.
type ReleaseUpload struct {
	Scope     string           `json:"scope"`
	Kind      string           `json:"-"` // Default for a single public type. The upload API takes kind per artifact.
	Plugin    string           `json:"plugin"`
	Version   string           `json:"version,omitempty"`
	PackID    string           `json:"pack_id,omitempty"`
	Artifacts []UploadArtifact `json:"artifacts"`
}

// UploadArtifact binds a local file to the exact bytes shown for approval.
// Local paths must never be serialized into an upload challenge.
type UploadArtifact struct {
	Name   string `json:"name"`
	Path   string `json:"-"`
	Kind   string `json:"kind,omitempty"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

var uploadIdentifier = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._+-]*$")

func validUploadID(s string, maxLength int) bool {
	return len(s) <= maxLength && uploadIdentifier.MatchString(s) && !strings.Contains(s, "..") && !strings.HasSuffix(s, ".")
}

func validUploadName(name string) bool {
	base := strings.TrimSuffix(strings.ToLower(name), ".sha256")
	return validUploadID(name, 180) && (strings.HasSuffix(base, ".zip") || strings.HasSuffix(base, ".exe") || strings.HasSuffix(base, ".tar.gz"))
}

func publicFolder(kind string) (string, error) {
	switch kind {
	case "demo":
		return "demos", nil
	case "example", "content-example", "project-example", "game-feature-example":
		return "examples", nil
	case "encrypted-plugin":
		return "plugins", nil
	default:
		return "", fmt.Errorf("unknown public release kind %q", kind)
	}
}

// Normalize a copy for upload so registry metadata keeps its top-level kind.
func (in ReleaseUpload) prepareArtifacts() (ReleaseUpload, error) {
	in.Artifacts = append([]UploadArtifact(nil), in.Artifacts...)
	kinds := make(map[string]string, len(in.Artifacts))
	for i := range in.Artifacts {
		a := &in.Artifacts[i]
		if in.Scope != "public-demo" {
			if a.Kind != "" {
				return in, errors.New("private uploads do not take per-file release kinds")
			}
			continue
		}
		if a.Kind == "" {
			a.Kind = in.Kind
			if a.Kind == "" {
				a.Kind = "demo" // Older direct upload callers omitted the public type.
			}
		}
		if in.Kind != "" && a.Kind != in.Kind {
			return in, fmt.Errorf("%s does not match the selected release kind", a.Name)
		}
		if _, err := publicFolder(a.Kind); err != nil {
			return in, err
		}
		payload := strings.TrimSuffix(strings.ToLower(a.Name), ".sha256")
		if prior := kinds[payload]; prior != "" && prior != a.Kind {
			return in, fmt.Errorf("mismatched release kind for %s and its checksum", payload)
		}
		kinds[payload] = a.Kind
	}
	return in, nil
}

// ReleaseUploadKey previews the destination before requesting a signature.
// A challenge that disagrees with this preview is never signed.
func ReleaseUploadKey(in ReleaseUpload, name string) (string, error) {
	if !validUploadName(name) {
		return "", fmt.Errorf("unsupported upload filename %q", name)
	}
	if !validUploadID(in.Plugin, 64) {
		return "", errors.New("invalid plugin identifier")
	}
	if in.Scope == "public-demo" {
		if in.Version != "" || in.PackID != "" {
			return "", errors.New("public-demo does not take a private version or pack ID")
		}
		slug := in.Plugin
		if strings.EqualFold(slug, "GorgeousLoadingscreens") {
			slug = "GorgeousLoadingscreens"
		}
		kind := in.Kind
		for _, file := range in.Artifacts {
			if file.Name == name && file.Kind != "" {
				kind = file.Kind
				break
			}
		}
		if kind == "" {
			kind = "demo"
		}
		folder, err := publicFolder(kind)
		if err != nil {
			return "", err
		}
		if kind == "encrypted-plugin" && !strings.HasSuffix(strings.TrimSuffix(strings.ToLower(name), ".sha256"), ".zip") {
			return "", errors.New("encrypted plugins require a ZIP archive or its checksum")
		}
		return "public/" + folder + "/" + slug + "/" + name, nil
	}
	if !validUploadID(in.Version, 80) {
		return "", errors.New("a valid private release version is required")
	}
	version := in.Version
	if !strings.HasPrefix(version, "v") {
		version = "v" + version
	}
	switch in.Scope {
	case "system":
		if in.PackID != "" {
			return "", errors.New("system uploads do not accept a pack ID")
		}
		return "systems/" + in.Plugin + "/" + version + "/" + name, nil
	case "integration-pack":
		if !validUploadID(in.PackID, 64) {
			return "", errors.New("invalid integration pack ID")
		}
		return "integration-packs/" + in.Plugin + "/" + in.PackID + "/" + version + "/" + name, nil
	default:
		return "", errors.New("unsupported release upload scope")
	}
}

// NewUploadArtifact prepares an individual file for a local preview.
func NewUploadArtifact(path string) (UploadArtifact, error) {
	a, _, err := inspectUploadFile(context.Background(), path)
	return a, err
}

// NewUploadArtifacts prepares a single selection and its adjacent checksum, if
// present. A sidecar selected directly is a standalone artifact.
func NewUploadArtifacts(path string) ([]UploadArtifact, error) {
	file, err := NewUploadArtifact(path)
	if err != nil {
		return nil, err
	}
	items := []UploadArtifact{file}
	if strings.HasSuffix(strings.ToLower(path), ".sha256") {
		return items, nil
	}
	sidecar := file.Path + ".sha256"
	info, err := os.Lstat(sidecar)
	if errors.Is(err, os.ErrNotExist) {
		return items, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return nil, errors.New("invalid adjacent SHA-256 sidecar")
	}
	meta, err := NewUploadArtifact(sidecar)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(sidecar)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(strings.TrimPrefix(string(data), "\ufeff"))
	if len(fields) == 0 || !strings.EqualFold(fields[0], file.SHA256) || fmt.Sprintf("%x", sha256.Sum256(data)) != meta.SHA256 {
		return nil, errors.New("the adjacent SHA-256 sidecar does not match the selected file")
	}
	return append(items, meta), nil
}

func inspectUploadFile(ctx context.Context, path string) (UploadArtifact, os.FileInfo, error) {
	if name := filepath.Base(path); !validUploadName(name) {
		return UploadArtifact{}, nil, fmt.Errorf("unsupported upload filename %q", name)
	}
	return inspectLocalFile(ctx, path)
}

// Internal update patches share the same streaming checks as release files
// without expanding the list of filenames accepted by Deliver files.
func inspectLocalFile(ctx context.Context, path string) (UploadArtifact, os.FileInfo, error) {
	var a UploadArtifact
	full, err := filepath.Abs(path)
	if err != nil {
		return a, nil, err
	}
	a.Name, a.Path = filepath.Base(full), full
	info, err := os.Lstat(full)
	if err != nil {
		return a, nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 5_000_000_000 {
		return a, nil, fmt.Errorf("%s must be a regular file of 1 to 5,000,000,000 bytes", a.Name)
	}
	f, err := os.Open(full)
	if err != nil {
		return a, nil, err
	}
	defer f.Close()
	digest := sha256.New()
	a.Size, err = io.Copy(digest, uploadReader{ctx: ctx, r: f})
	if err != nil {
		return a, nil, err
	}
	if !sameUploadFile(f, info) || a.Size != info.Size() {
		return a, nil, fmt.Errorf("%s changed during hashing", a.Name)
	}
	a.SHA256 = hex.EncodeToString(digest.Sum(nil))
	return a, info, nil
}

func sameUploadFile(f *os.File, expected os.FileInfo) bool {
	actual, err := f.Stat()
	return err == nil && os.SameFile(actual, expected) && actual.Size() == expected.Size() && actual.ModTime().Equal(expected.ModTime())
}

type uploadReader struct {
	ctx context.Context
	r   io.Reader
}

func (in uploadReader) Read(p []byte) (int, error) {
	if err := in.ctx.Err(); err != nil {
		return 0, err
	}
	return in.r.Read(p)
}

type uploadChallenge struct {
	Success     bool
	ChallengeID string `json:"ChallengeId"`
	Challenge   string
	Scope       string
	Keys        []string
}

type uploadGrant struct {
	Name, Key, UploadURL string
	Headers              map[string]string
}

type uploadTargets struct {
	Success bool
	Uploads []uploadGrant
}

// Single-file delivery can also select ZIPs from older releases. Apply the
// plugin encryption requirement even when no release.json is available.
func CheckPublicArchive(path string) error {
	return checkPublicZIP(path, false)
}

func checkPublicZIP(path string, requirePlugin bool) error {
	if !strings.EqualFold(filepath.Ext(path), ".zip") {
		if requirePlugin {
			return errors.New("encrypted plugins require a ZIP archive")
		}
		return nil
	}
	r, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("cannot verify public ZIP %s: %w", filepath.Base(path), err)
	}
	defer r.Close()
	hasPlugin, encrypted := false, true
	for _, file := range r.File {
		if !file.FileInfo().IsDir() {
			hasPlugin = hasPlugin || strings.EqualFold(filepath.Ext(file.Name), ".uplugin")
			encrypted = encrypted && file.Flags&1 != 0 && file.Method == 99
		}
	}
	if hasPlugin && !encrypted {
		return fmt.Errorf("%s contains an unencrypted plugin. Export it with Prepare Plugin for Publishing first", filepath.Base(path))
	}
	if requirePlugin && !hasPlugin {
		return fmt.Errorf("%s does not contain a plugin descriptor", filepath.Base(path))
	}
	return nil
}

func releaseClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		Transport:     consentTransport{},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func postReleaseRequest(ctx context.Context, route string, input, output any) error {
	return postPublisherRequest(ctx, "releases/"+route, input, output, 30*time.Second)
}

type publisherResponseError struct {
	route  string
	status int
}

func (e *publisherResponseError) Error() string {
	return fmt.Sprintf("release %s rejected (HTTP %d)", e.route, e.status)
}

func postPublisherRequest(ctx context.Context, route string, input, output any, timeout time.Duration) error {
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, BaseURL+"/"+route, bytes.NewReader(data))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := metadataClient(timeout).Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return &publisherResponseError{route, response.StatusCode}
	}
	limit := int64(2 << 20)
	if route == "releases/browse" || route == "releases/stored-register" {
		limit = 4 << 20 // Includes existing files retained by a batch registration.
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, limit)).Decode(output); err != nil {
		return fmt.Errorf("invalid release %s response: %w", route, err)
	}
	return nil
}

// UploadRelease is called only after approval. Rehash every artifact, sign one
// challenge and validate every returned target before starting the first PUT.
// Progress reports bytes per file. A nil callback disables progress reporting.
func UploadRelease(ctx context.Context, in ReleaseUpload, sign func(challenge string) (string, error), progress func(name string, sent, total int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if sign == nil {
		return errors.New("release upload requires a publisher signer")
	}
	if len(in.Artifacts) == 0 || len(in.Artifacts) > 64 {
		return errors.New("select 1 to 64 release files")
	}
	in, err := in.prepareArtifacts()
	if err != nil {
		return err
	}
	keys := make([]string, len(in.Artifacts))
	local := make([]os.FileInfo, len(in.Artifacts))
	seen := make(map[string]bool, len(in.Artifacts))
	for i, a := range in.Artifacts {
		key, err := ReleaseUploadKey(in, a.Name)
		if err != nil {
			return err
		}
		if seen[strings.ToLower(key)] {
			return fmt.Errorf("duplicate destination %s", key)
		}
		seen[strings.ToLower(key)] = true
		keys[i] = key
		actual, info, err := inspectUploadFile(ctx, a.Path)
		if err != nil {
			return err
		}
		if actual.Name != a.Name || actual.Size != a.Size || actual.SHA256 != a.SHA256 {
			return fmt.Errorf("%s does not match the approved release inventory", a.Name)
		}
		if in.Scope == "public-demo" && !strings.HasSuffix(strings.ToLower(a.Name), ".sha256") {
			if err := checkPublicZIP(actual.Path, a.Kind == "encrypted-plugin"); err != nil {
				return err
			}
		}
		local[i] = info
		in.Artifacts[i].Path = actual.Path
	}

	var challenge uploadChallenge
	if err := postReleaseRequest(ctx, "upload-challenge", in, &challenge); err != nil {
		return err
	}
	if !challenge.Success || challenge.ChallengeID == "" || challenge.Challenge == "" || challenge.Scope != in.Scope || len(challenge.Keys) != len(keys) {
		return errors.New("invalid release upload challenge")
	}
	var expected strings.Builder
	fmt.Fprintf(&expected, "Gorgeous Release Upload\nChallenge %s\nScope %s", challenge.ChallengeID, in.Scope)
	for i, key := range keys {
		a := in.Artifacts[i]
		fmt.Fprintf(&expected, "\n%s %d %s", a.SHA256, a.Size, key)
		if challenge.Keys[i] != key {
			return fmt.Errorf("challenge does not match approved destination %s", key)
		}
	}
	if !validUploadID(challenge.ChallengeID, 64) || expected.String() != challenge.Challenge {
		return errors.New("release signature request does not match approved file hashes")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	signature, err := sign(challenge.Challenge)
	if err != nil {
		return err
	}
	if signature == "" {
		return errors.New("publisher did not sign the upload challenge")
	}

	var response uploadTargets
	proof := map[string]string{"challenge_id": challenge.ChallengeID, "signature": signature}
	if err := postReleaseRequest(ctx, "upload-urls", proof, &response); err != nil {
		return err
	}
	if !response.Success || len(response.Uploads) != len(keys) {
		return errors.New("incomplete set of release upload URLs")
	}
	grants := make(map[string]uploadGrant, len(keys))
	for _, grant := range response.Uploads {
		if _, found := grants[grant.Key]; found {
			return errors.New("duplicate release upload URL")
		}
		grants[grant.Key] = grant
	}
	for i, key := range keys {
		if err := validateGrant(grants[key], in.Artifacts[i]); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	client := releaseClient(time.Hour)
	for i, key := range keys {
		if err := putReleaseFile(ctx, client, grants[key], in.Artifacts[i], local[i], progress); err != nil {
			return fmt.Errorf("upload %s failed after %d of %d files: %w", key, i, len(keys), err)
		}
	}
	return nil
}

// Treat presigned URLs as temporary credentials. Never include a URL, a
// response body or a raw transport error containing its query in status logs.
func validateGrant(g uploadGrant, a UploadArtifact) error {
	u, err := url.Parse(g.UploadURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || g.Name != a.Name {
		return errors.New("invalid or missing HTTPS upload target")
	}
	raw, err := hex.DecodeString(a.SHA256)
	if err != nil {
		return err
	}
	expected := base64.StdEncoding.EncodeToString(raw)
	checksum := u.Query().Get("x-amz-checksum-sha256")
	for name, value := range g.Headers {
		if strings.ContainsAny(name+value, "\r\n") {
			return errors.New("invalid signed header")
		}
		switch strings.ToLower(name) {
		case "content-length":
			if value != strconv.FormatInt(a.Size, 10) {
				return errors.New("signed upload size differs from approved size")
			}
		case "x-amz-checksum-sha256":
			if value != expected {
				return errors.New("signed checksum differs from approved SHA-256")
			}
			checksum = value
		case "content-type", "x-amz-sdk-checksum-algorithm":
		default:
			return errors.New("unexpected signed upload header")
		}
	}
	if checksum != expected {
		return errors.New("missing or incorrect SHA-256 upload checksum")
	}
	return nil
}

type releaseStream struct {
	r          io.Reader
	artifact   UploadArtifact
	sent, last int64
	digest     func() string
	progress   func(string, int64, int64)
}

func (s *releaseStream) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.sent += int64(n)
	if s.sent > s.artifact.Size || s.sent == s.artifact.Size && s.digest() != s.artifact.SHA256 {
		return 0, errors.New("source changed while streaming")
	}
	if s.progress != nil && n > 0 && (s.sent == s.artifact.Size || s.sent-s.last >= 1<<20) {
		s.progress(s.artifact.Name, s.sent, s.artifact.Size)
		s.last = s.sent
	}
	return n, err
}

func putReleaseFile(ctx context.Context, client *http.Client, grant uploadGrant, a UploadArtifact, info os.FileInfo, progress func(string, int64, int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.Open(a.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	if !sameUploadFile(f, info) {
		return errors.New("file changed after approval")
	}
	digest := sha256.New()
	body := &releaseStream{
		r: io.TeeReader(uploadReader{ctx: ctx, r: f}, digest), artifact: a, progress: progress,
		digest: func() string { return hex.EncodeToString(digest.Sum(nil)) },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, grant.UploadURL, body)
	if err != nil {
		return errors.New("invalid release upload request")
	}
	req.ContentLength = a.Size
	for name, value := range grant.Headers {
		if !strings.EqualFold(name, "content-length") {
			req.Header.Set(name, value)
		}
	}
	if progress != nil {
		progress(a.Name, 0, a.Size)
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("storage upload interrupted, check the file and HTTPS connection")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("storage returned HTTP %d", resp.StatusCode)
	}
	_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 65536))
	if err != nil {
		return errors.New("incomplete storage response")
	}
	return nil
}
