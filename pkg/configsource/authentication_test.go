package configsource

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/lush/blowball/pkg/configsource/configsourcetest"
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

type authenticationLogBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (b *authenticationLogBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Write(data)
}

func (b *authenticationLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

func TestLoadNacosAuthenticationDoesNotLogExtraTokenBytes(t *testing.T) {
	clearBootstrapEnv(t)
	captured := &authenticationLogBuffer{}
	previous := log.Writer()
	log.SetOutput(captured)
	t.Cleanup(func() { log.SetOutput(previous) })

	server := configsourcetest.NewServer(t, "authenticated config")
	var closesConnection atomic.Bool
	server.SetAuthHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		closesConnection.Store(r.Close)
		conn, writer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack authentication response: %v", err)
			return
		}
		t.Cleanup(func() { _ = conn.Close() })
		const body = `{"accessToken":"MAY_LEAK_TOKEN","tokenTtl":18000}`
		_, err = fmt.Fprintf(writer, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s\naccessToken=MAY_LEAK_TOKEN\n", len(body), body)
		if err != nil {
			t.Errorf("write authentication response: %v", err)
			return
		}
		if err := writer.Flush(); err != nil {
			t.Errorf("flush authentication response: %v", err)
		}
	}))
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
	t.Setenv("BLOWBALL_NACOS_USERNAME", "test-user")
	t.Setenv("BLOWBALL_NACOS_PASSWORD", "test-password")
	t.Setenv("BLOWBALL_NACOS_TIMEOUT", "1s")

	content, _, err := Load("unused.yaml", "blowball-api.yaml")
	require.NoError(t, err)
	assert.Equal(t, "authenticated config", string(content))
	assert.True(t, closesConnection.Load(), "authentication must close the connection rather than enter an idle read loop")
	assert.NotContains(t, captured.String(), "MAY_LEAK_TOKEN")
	assert.Equal(t, 1, server.AuthenticationRequests())
	assert.Len(t, server.Queries(), 1)
	assert.Zero(t, server.ActiveStreams())
}
