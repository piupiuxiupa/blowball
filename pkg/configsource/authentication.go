package configsource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nacos-group/nacos-sdk-go/v2/common/http_agent"
)

// authenticationAgent guards the SDK's HTTP login boundary. The SDK logs and
// ignores login errors, so the caller must validate login before constructing
// its background clients and retain any later authentication failure.
type authenticationAgent struct {
	http_agent.HttpAgent
	client http.Client
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	err    error
	cache  bool
	replay []byte
}

func newAuthenticationAgent() *authenticationAgent {
	ctx, cancel := context.WithCancel(context.Background())
	return &authenticationAgent{
		ctx: ctx, cancel: cancel,
		cache: true,
		client: http.Client{
			Transport: &http.Transport{
				Proxy:             http.ProxyFromEnvironment,
				ForceAttemptHTTP2: true,
				DisableKeepAlives: true,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errors.New("authentication redirects are not allowed")
			},
		},
	}
}

func (a *authenticationAgent) Post(path string, header http.Header, timeoutMs uint64, params map[string]string) (*http.Response, error) {
	a.mu.Lock()
	if a.replay != nil {
		data := a.replay
		a.replay = nil
		a.mu.Unlock()
		return loginResponse(data), nil
	}
	a.mu.Unlock()

	values := make(url.Values, len(params))
	for key, value := range params {
		values.Set(key, value)
	}
	ctx, cancel := context.WithTimeout(a.ctx, time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(values.Encode()))
	if err != nil {
		return nil, a.fail(err)
	}
	request.Header = header.Clone()
	response, err := a.client.Do(request)
	if err != nil {
		return nil, a.fail(err)
	}
	data, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20+1))
	closeErr := response.Body.Close()
	if readErr != nil {
		return nil, a.fail(readErr)
	}
	if closeErr != nil {
		return nil, a.fail(closeErr)
	}
	if response.StatusCode != http.StatusOK || len(data) > 1<<20 {
		return nil, a.fail(errors.New("authentication failed"))
	}
	var login struct {
		Token string `json:"accessToken"`
		TTL   int64  `json:"tokenTtl"`
	}
	if err := json.Unmarshal(data, &login); err != nil || login.Token == "" || login.TTL <= 0 {
		return nil, a.fail(errors.New("authentication response is invalid"))
	}

	a.mu.Lock()
	if a.cache {
		// Reuse the successful preflight response for the SDK's initial login:
		// one network exchange, with no second chance after a rejected login.
		a.replay = bytes.Clone(data)
		a.cache = false
	}
	a.mu.Unlock()
	return loginResponse(data), nil
}

func loginResponse(data []byte) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(data))}
}

func (a *authenticationAgent) fail(err error) error {
	safe := safeSDKError(err)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err == nil {
		a.err = safe
	}
	return safe
}

func (a *authenticationAgent) close() {
	a.cancel()
	a.client.CloseIdleConnections()
}

func (a *authenticationAgent) failure() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.err
}
