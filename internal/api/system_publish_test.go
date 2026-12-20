package api

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"gorgeous-installer/internal/delta"
	"gorgeous-installer/internal/deltacache"
)

func publishFixture(t *testing.T, seed int64, version string) ([]byte, string) {
	t.Helper()
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	asset := make([]byte, 256<<10)
	_, _ = rand.New(rand.NewSource(seed)).Read(asset)
	for _, entry := range []struct {
		name string
		data []byte
	}{
		{"version.txt", []byte(version)},
		{"Content/Common.uasset", asset},
	} {
		w, err := z.Create(entry.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(entry.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes(), fmt.Sprintf("%x", sha256.Sum256(data.Bytes()))
}

func mockSystemPublisher(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	isolatePublisherCache(t)
	t.Setenv("GORGEOUS_ALLOW_NETWORK", "1")
	t.Setenv("GORGEOUS_OFFLINE", "")
	server := httptest.NewTLSServer(handler)
	oldURL, oldTransport := BaseURL, http.DefaultTransport
	BaseURL, http.DefaultTransport = server.URL, server.Client().Transport
	t.Cleanup(func() {
		server.Close()
		BaseURL, http.DefaultTransport = oldURL, oldTransport
	})
}

func deltaOffer(p *PublishDelta) PublishResponse {
	raw, _ := hex.DecodeString(p.PatchSHA256)
	return PublishResponse{
		Success: true, UploadMode: "delta", UploadUrl: BaseURL + "/patch", FinalizeToken: "one-use",
		Headers: map[string]string{
			"Content-Type": "application/octet-stream", "Content-Length": strconv.FormatInt(p.PatchSize, 10),
			"x-amz-checksum-sha256": base64.StdEncoding.EncodeToString(raw),
		},
	}
}

func TestPublisherDeltaRoundTrip(t *testing.T) {
	const system = "GorgeousInstaller-Bin"
	const route = "/systems/" + system
	base, baseHash := publishFixture(t, 22, "v1")
	next, nextHash := publishFixture(t, 22, "v2.0.0")
	path := filepath.Join(t.TempDir(), "payload.zip")
	uploadedPatch := make(chan []byte, 1)
	var putCount, finalized atomic.Int32

	mockSystemPublisher(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET " + route + "/challenge":
			if putCount.Load() == 0 {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"Success":false,"Error":"SystemNotFound","Challenge":"new"}`)
				return
			}
			fmt.Fprintf(w, `{"Success":true,"Challenge":"existing","DeltaBase":{"Version":"v1","ChecksumSha256":%q}}`, baseHash)
		case "POST " + route + "/publish":
			var request PublishRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode request: %v", err)
				w.WriteHeader(400)
				return
			}
			if request.Version == "v1" {
				if request.Checksum != baseHash || request.Delta != nil || request.PayloadSize != int64(len(base)) {
					t.Errorf("full publish mismatch: %+v", request)
				}
				digest := sha256.Sum256(base)
				fmt.Fprintf(w, `{"Success":true,"UploadUrl":%q,"Headers":{"Content-Type":"application/zip","Content-Length":"%d","x-amz-checksum-sha256":%q}}`, BaseURL+"/full", len(base), base64.StdEncoding.EncodeToString(digest[:]))
				return
			}
			d := request.Delta
			if d == nil || request.PayloadSize != 0 || d.BaseSHA256 != baseHash || d.BaseVersion != "v1" || d.TargetSize != int64(len(next)) ||
				d.PatchSize <= 0 || d.PatchSize > int64(len(next))/10 || request.Checksum != nextHash || request.Signature != "proof" {
				t.Errorf("bad patch metadata: %+v / %+v", request, d)
				w.WriteHeader(400)
				return
			}
			_ = json.NewEncoder(w).Encode(deltaOffer(d))
		case "PUT /full":
			payload, err := io.ReadAll(r.Body)
			digest := sha256.Sum256(base)
			if err != nil || !bytes.Equal(payload, base) || putCount.Add(1) != 1 || r.Header.Get("Content-Type") != "application/zip" ||
				r.Header.Get("x-amz-checksum-sha256") != base64.StdEncoding.EncodeToString(digest[:]) {
				t.Error("expected full base ZIP exactly once")
			}
		case "PUT /patch":
			patch, err := io.ReadAll(r.Body)
			sum := sha256.Sum256(patch)
			if err != nil || !bytes.HasPrefix(patch, []byte("GTD1")) || putCount.Add(1) != 2 || int64(len(patch)) != r.ContentLength ||
				r.Header.Get("Content-Type") != "application/octet-stream" || r.Header.Get("x-amz-checksum-sha256") != base64.StdEncoding.EncodeToString(sum[:]) {
				t.Error("invalid patch PUT")
				w.WriteHeader(400)
				return
			}
			uploadedPatch <- patch
		case "POST " + route + "/publish/finalize":
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["token"] != "one-use" || putCount.Load() != 2 || finalized.Add(1) != 1 {
				t.Error("expected exactly one finalization after upload")
			}
			fmt.Fprint(w, `{"Success":true}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	})
	for i, data := range [][]byte{base, next} {
		challenge, err := RequestPublishChallenge(t.Context(), system)
		if i == 0 && (!errors.Is(err, ErrSystemNotFound) || challenge.Challenge != "new" || challenge.DeltaBase != nil) ||
			i == 1 && (err != nil || challenge.Challenge != "existing" || challenge.DeltaBase == nil) {
			t.Fatalf("wrong challenge response: %+v %v", challenge, err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		result, err := PublishSystem(t.Context(), system, PublishRequest{Version: fmt.Sprintf("v%d", i+1), Signature: "proof"}, path, challenge.DeltaBase, nil)
		if err != nil || (i == 1 && !strings.Contains(result, "saved")) {
			t.Fatalf("unexpected result %q: %v", result, err)
		}
		t.Log(result)
	}
	cache, _ := publisherCachePath(system)
	if finalized.Load() != 1 || putCount.Load() != 2 || len(uploadedPatch) != 1 || deltacache.Verify(cache, baseHash) != nil {
		t.Fatal("patch was not validated or overwrote the full base")
	}
	deltaPath := filepath.Join(t.TempDir(), "update.gtd")
	patch := <-uploadedPatch
	t.Logf("%d bytes uploaded for %d byte target", len(patch), len(next))
	if err := os.WriteFile(deltaPath, patch, 0600); err != nil {
		t.Fatal(err)
	}
	rebuilt := filepath.Join(t.TempDir(), "rebuilt.zip")
	if err := delta.Apply(cache, deltaPath, rebuilt, baseHash, nextHash, int64(len(next))); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(rebuilt)
	if err != nil || !bytes.Equal(b, next) {
		t.Fatal("uploaded update did not reconstruct the exact ZIP")
	}
}

func TestPublisherDeltaFallbackBoundary(t *testing.T) {
	prev, hash := publishFixture(t, 8, "v1")
	smallChange, _ := publishFixture(t, 8, "v2")
	fullChange, _ := publishFixture(t, 9, "v2")
	for _, tc := range []struct {
		name            string
		full            bool
		puts, finalizes int32
	}{
		{"empty-cache", true, 1, 0}, {"corrupt-cache", true, 1, 0},
		{"forced", true, 1, 0}, {"inefficient", true, 1, 0},
		{"missing-mode", false, 0, 0}, {"missing-token", false, 0, 0},
		{"bad-checksum", false, 0, 0}, {"put-failed", false, 1, 0},
		{"finalize-failed", false, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expected := smallChange
			if tc.name == "inefficient" {
				expected = fullChange
			}
			checksum := fmt.Sprintf("%x", sha256.Sum256(expected))
			var offers, puts, finalizes atomic.Int32
			mockSystemPublisher(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /systems/pack/publish":
					var request PublishRequest
					if json.NewDecoder(r.Body).Decode(&request) != nil || (request.Delta == nil) != tc.full || request.Checksum != checksum || offers.Add(1) > 1 {
						t.Errorf("unexpected publication: %+v", request)
						w.WriteHeader(400)
						return
					}
					if tc.full {
						fmt.Fprintf(w, `{"Success":true,"UploadUrl":%q}`, BaseURL+"/full")
						return
					}
					offer := deltaOffer(request.Delta)
					switch tc.name {
					case "missing-mode":
						offer.UploadMode = ""
					case "missing-token":
						offer.FinalizeToken = ""
					case "bad-checksum":
						offer.Headers["x-amz-checksum-sha256"] = "invalid"
					}
					_ = json.NewEncoder(w).Encode(offer)
				case "PUT /full":
					data, err := io.ReadAll(r.Body)
					if err != nil || !bytes.Equal(data, expected) || puts.Add(1) != 1 || !tc.full {
						t.Error("unexpected full PUT")
					}
				case "PUT /patch":
					puts.Add(1)
					if tc.name == "put-failed" {
						w.WriteHeader(http.StatusBadGateway)
					}
				case "POST /systems/pack/publish/finalize":
					finalizes.Add(1)
					fmt.Fprint(w, `{"Success":false}`)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			})
			cache, _ := publisherCachePath("pack")
			src := filepath.Join(t.TempDir(), "payload.zip")
			if tc.name != "empty-cache" {
				if os.WriteFile(src, prev, 0600) != nil || deltacache.Save(cache, src, hash) != nil {
					t.Fatal("fixture setup failed")
				}
				if tc.name == "corrupt-cache" && os.WriteFile(cache, []byte("damaged"), 0600) != nil {
					t.Fatal("corrupt fixture setup failed")
				}
			}
			if err := os.WriteFile(src, expected, 0600); err != nil {
				t.Fatal(err)
			}
			base := &DeltaBase{"v1", hash}
			if tc.name == "forced" {
				base = nil
			}
			summary, err := PublishSystem(t.Context(), "pack", PublishRequest{Version: "v2", Signature: "proof"}, src, base, nil)
			if tc.full {
				if err != nil || !strings.Contains(summary, "Full ZIP") || deltacache.Verify(cache, checksum) != nil {
					t.Fatalf("expected full upload with refreshed base: %v, %q", err, summary)
				}
			} else if err == nil || strings.Contains(err.Error(), "one-use") || deltacache.Verify(cache, hash) != nil {
				t.Fatalf("unsafe fallback or cache replacement: %v", err)
			}
			if offers.Load() != 1 || puts.Load() != tc.puts || finalizes.Load() != tc.finalizes {
				t.Fatalf("unexpected requests: %d/%d/%d", offers.Load(), puts.Load(), finalizes.Load())
			}
		})
	}
}
