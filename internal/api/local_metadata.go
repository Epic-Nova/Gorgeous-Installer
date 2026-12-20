package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path"
	"strings"
	"sync/atomic"
	"time"
)

const apiHost = "api.gorgeous.simsalabim.studio"
const localAPIHost = apiHost + ":8080"

var localHTTP atomic.Bool

// ConfigureLocalHTTP never changes BaseURL, object downloads or network consent.
func ConfigureLocalHTTP(developerMode, requested bool) {
	localHTTP.Store(developerMode && requested)
}

func LocalHTTPEnabled() bool {
	return localHTTP.Load()
}

func metadataClient(timeout time.Duration) *http.Client {
	client := releaseClient(timeout) // Never follow a redirect with publisher credentials.
	client.Transport = consentTransport{metadata: true}
	return client
}

// Only the cloned metadata request can reach this transport. It has no proxy
// and dials a numeric address, even if the hosts mapping changes after lookup.
var loopbackTransport = &http.Transport{
	Proxy:       nil,
	DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
}

func localMetadataRoundTrip(req *http.Request, lookup func(context.Context, string) ([]net.IPAddr, error), transport http.RoundTripper) (*http.Response, error) {
	u := req.URL
	if u.Scheme != "https" || u.Host != apiHost || u.User != nil || u.Opaque != "" || u.Fragment != "" ||
		(req.Host != "" && req.Host != apiHost) || !strings.HasPrefix(u.Path, "/api/v1/") ||
		u.Path != path.Clean(u.Path) || strings.Contains(u.Path, "\\") || u.RawPath != "" || req.Method == http.MethodPut {
		return nil, errors.New("local development mode only accepts Gorgeous API metadata")
	}
	addrs, err := lookup(req.Context(), apiHost)
	if err != nil || !onlyLocalAddresses(addrs) {
		return nil, errors.New("local HTTP API blocked: map " + apiHost + " exclusively to loopback (127.0.0.1) or turn off local HTTP")
	}
	local := req.Clone(req.Context())
	local.URL.Scheme = "http"
	local.URL.Host = "127.0.0.1:8080"
	local.Host = localAPIHost
	return transport.RoundTrip(local)
}

func onlyLocalAddresses(addrs []net.IPAddr) bool {
	hasIPv4 := false
	for _, addr := range addrs {
		if !addr.IP.IsLoopback() {
			return false
		}
		hasIPv4 = hasIPv4 || addr.IP.Equal(net.IPv4(127, 0, 0, 1))
	}
	return hasIPv4
}
