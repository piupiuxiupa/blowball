package configsource

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthenticationAgentRejectsHTTPSDowngradeRedirect(t *testing.T) {
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var received atomic.Int32
			sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer sink.Close()
			origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, sink.URL+"/login", code)
			}))
			defer origin.Close()
			agent := newAuthenticationAgent()
			defer agent.close()
			roots := x509.NewCertPool()
			roots.AddCert(origin.Certificate())
			agent.client.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: roots}
			response, err := agent.Post(origin.URL+"/login", http.Header{}, 1000, map[string]string{
				"username": "MAY_LEAK_USER", "password": "MAY_LEAK_PASSWORD",
			})
			require.Error(t, err)
			assert.Nil(t, response)
			assert.Zero(t, received.Load(), "trusted HTTPS must not replay credentials to a plaintext destination")
			assert.Error(t, agent.failure())
			assert.NotContains(t, fmt.Sprintf("%+v", err), "MAY_LEAK")
		})
	}
}

func TestAuthenticationAgentRejectsUntrustedHTTPS(t *testing.T) {
	var received atomic.Int32
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		_, _ = w.Write([]byte(`{"accessToken":"MAY_LEAK_TOKEN","tokenTtl":18000}`))
	}))
	defer origin.Close()
	agent := newAuthenticationAgent()
	defer agent.close()
	response, err := agent.Post(origin.URL+"/login", http.Header{}, 1000, map[string]string{
		"username": "MAY_LEAK_USER", "password": "MAY_LEAK_PASSWORD",
	})
	require.Error(t, err)
	assert.Nil(t, response)
	assert.Zero(t, received.Load(), "certificate validation must fail before a credential request is received")
}
