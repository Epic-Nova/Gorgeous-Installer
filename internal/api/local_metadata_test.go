package api

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type inspectMetadata func(*http.Request) (*http.Response, error)

func (f inspectMetadata) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestLocalMetadataRouting(t *testing.T) {
	if loopbackTransport.Proxy != nil {
		t.Fatal("local metadata transport must bypass proxies")
	}
	for _, route := range []struct{ method, path string }{
		{"GET", "systems/all"}, {"PATCH", "systems/Test"}, {"DELETE", "systems/Test/versions/v1"},
		{"POST", "releases/upload-challenge"}, {"POST", "releases/manage"},
		{"POST", "systems/Test/publish/finalize"}, {"GET", "installer/update-check?type=source"},
	} {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			target := "https://" + apiHost + "/api/v1/" + route.path
			req, err := http.NewRequest(route.method, target, strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			lookup := func(_ context.Context, host string) ([]net.IPAddr, error) {
				if host != apiHost {
					t.Fatal("wrong API hostname")
				}
				return []net.IPAddr{{IP: net.IPv4(127, 0, 0, 1)}, {IP: net.IPv6loopback}}, nil
			}
			send := inspectMetadata(func(local *http.Request) (*http.Response, error) {
				if local.URL.String() != "http://127.0.0.1:8080/api/v1/"+route.path || local.Host != apiHost+":8080" ||
					local.Method != req.Method || local.Header.Get("Content-Type") != "application/json" {
					t.Fatalf("unexpected local request %s %s host %s", local.Method, local.URL, local.Host)
				}
				data, err := io.ReadAll(local.Body)
				local.Body.Close()
				if err != nil || string(data) != "{}" {
					t.Fatal("request body lost")
				}
				return &http.Response{StatusCode: 422, Body: http.NoBody}, nil
			})
			resp, err := localMetadataRoundTrip(req, lookup, send)
			if err != nil || resp.StatusCode != 422 || req.URL.String() != target || req.Host != apiHost {
				t.Fatalf("metadata request was lost or original URL was mutated: %v", err)
			}
		})
	}
}

func TestLocalMetadataRejectsForeignTargetsAndMappings(t *testing.T) {
	fail := inspectMetadata(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected send"); return nil, nil })
	local := net.IPAddr{IP: net.IPv4(127, 0, 0, 1)}
	remote := net.IPAddr{IP: net.IPv4(192, 0, 2, 1)}
	for _, mapping := range [][]net.IPAddr{nil, {remote}, {local, remote}, {{IP: net.IPv6loopback}}} {
		req, _ := http.NewRequest("GET", BaseURL+"/systems", nil)
		if _, err := localMetadataRoundTrip(req, func(context.Context, string) ([]net.IPAddr, error) { return mapping, nil }, fail); err == nil {
			t.Fatal("accepted unusable or external mapping")
		}
	}
	badDNS := func(context.Context, string) ([]net.IPAddr, error) { return nil, errors.New("offline") }
	req, _ := http.NewRequest("GET", BaseURL+"/systems", nil)
	if _, err := localMetadataRoundTrip(req, badDNS, fail); err == nil {
		t.Fatal("missing mapping fell back to production")
	}
	for _, raw := range []string{
		"http://" + apiHost + "/api/v1/systems", "https://" + apiHost + ":8080/api/v1/systems",
		"https://" + apiHost + ".example/api/v1/systems", "https://127.0.0.1:8080/api/v1/systems",
		"https://user@" + apiHost + "/api/v1/systems", "https://" + apiHost + "/api/v11/systems",
		BaseURL + "/../admin", BaseURL + "/%2e%2e/admin", BaseURL + "/systems#fragment",
	} {
		req, err := http.NewRequest("GET", raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := localMetadataRoundTrip(req, func(context.Context, string) ([]net.IPAddr, error) {
			t.Fatal("lookup attempted for an invalid endpoint")
			return nil, nil
		}, fail); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestLocalMetadataRequiresActiveDeveloperModeAndConsent(t *testing.T) {
	t.Cleanup(func() { ConfigureLocalHTTP(false, false) })
	for _, flags := range [][2]bool{{false, false}, {false, true}, {true, false}, {true, true}} {
		ConfigureLocalHTTP(flags[0], flags[1])
		if LocalHTTPEnabled() != (flags[0] && flags[1]) {
			t.Fatal("developer gate mismatch")
		}
	}
	original := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = original })
	http.DefaultTransport = inspectMetadata(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" {
			t.Fatal("unexpected HTTP transfer")
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})
	t.Setenv("GORGEOUS_OFFLINE", "1")
	t.Setenv("GORGEOUS_ALLOW_NETWORK", "1")
	if _, err := httpClient.Get(BaseURL + "/systems"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("offline bypass: %v", err)
	}
	t.Setenv("GORGEOUS_OFFLINE", "")
	t.Setenv("GORGEOUS_ALLOW_NETWORK", "")
	if _, err := httpClient.Get(BaseURL + "/systems"); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("consent bypass: %v", err)
	}
	t.Setenv("GORGEOUS_ALLOW_NETWORK", "1")
	for _, c := range []*http.Client{http.DefaultClient, releaseClient(time.Second)} {
		if _, err := c.Get("http://" + localAPIHost + "/api/v1/downloads/token"); err == nil {
			t.Fatal("accepted HTTP object")
		}
		for _, raw := range []string{BaseURL + "/downloads/token", "https://test.s3.amazonaws.com/object.zip"} {
			resp, err := c.Get(raw)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
		}
	}
	ConfigureLocalHTTP(false, true)
	resp, err := httpClient.Get(BaseURL + "/systems")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

func TestLocalMetadataAgainstDevelopmentServer(t *testing.T) {
	if os.Getenv("GORGEOUS_TEST_LOCAL_API_8080") != "1" {
		t.Skip("requires local Laravel and loopback hosts mapping")
	}
	t.Setenv("GORGEOUS_ALLOW_NETWORK", "1")
	t.Setenv("GORGEOUS_OFFLINE", "")
	ConfigureLocalHTTP(true, true)
	t.Cleanup(func() { ConfigureLocalHTTP(false, false) })
	for _, route := range []string{"upload-challenge", "manage-challenge"} {
		var out struct{}
		err := postReleaseRequest(t.Context(), route, struct{}{}, &out)
		if err == nil || !strings.Contains(err.Error(), "HTTP 422") {
			t.Fatalf("empty %s should fail validation with HTTP 422, got %v", route, err)
		}
	}
}
