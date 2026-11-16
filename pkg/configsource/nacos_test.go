package configsource

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lush/blowball/pkg/configsource/configsourcetest"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/cache"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadNacosFetchesOnceAndCloses(t *testing.T) {
	clearBootstrapEnv(t)
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", "nacos.example.invalid:8848")
	for _, dataID := range []string{"blowball-api.yaml", "blowball-agent.yaml", "blowball-scheduler.yaml"} {
		t.Run(dataID, func(t *testing.T) {
			fake := &fakeConfigClient{content: "jwt:\n  secret: ${JWT_SECRET}\n"}
			created := 0
			content, source, err := load("does-not-exist.yaml", dataID, func(cfg bootstrap) (configClient, error) {
				created++
				assert.Equal(t, dataID, cfg.dataID)
				assert.Equal(t, "BLOWBALL", cfg.group)
				assert.Empty(t, cfg.namespaceID)
				return fake, nil
			})
			require.NoError(t, err)
			assert.Equal(t, "jwt:\n  secret: ${JWT_SECRET}\n", string(content), "source acquisition must not expand or parse YAML")
			assert.Equal(t, "nacos:public/BLOWBALL/"+dataID, source)
			assert.Equal(t, 1, created)
			require.Len(t, fake.calls, 1)
			assert.Equal(t, dataID, fake.calls[0].DataId)
			assert.Equal(t, "BLOWBALL", fake.calls[0].Group)
			assert.Nil(t, fake.calls[0].OnChange)
			assert.Equal(t, 1, fake.closed)
			assert.Zero(t, fake.listens)
		})
	}
}

func TestLoadNacosUsesOverrides(t *testing.T) {
	clearBootstrapEnv(t)
	for key, value := range map[string]string{
		"BLOWBALL_NACOS_ENABLED":      "true",
		"BLOWBALL_NACOS_SERVER_ADDR":  "nacos.example.invalid:8848",
		"BLOWBALL_NACOS_NAMESPACE_ID": "namespace-test",
		"BLOWBALL_NACOS_GROUP":        "group-test",
		"BLOWBALL_NACOS_DATA_ID":      "api-custom.yaml",
		"BLOWBALL_NACOS_TIMEOUT":      "750ms",
	} {
		t.Setenv(key, value)
	}
	fake := &fakeConfigClient{content: "remote content"}
	content, source, err := load("unused.yaml", "blowball-api.yaml", func(cfg bootstrap) (configClient, error) {
		assert.Equal(t, "namespace-test", cfg.namespaceID)
		assert.Equal(t, 750*time.Millisecond, cfg.timeout)
		return fake, nil
	})
	require.NoError(t, err)
	assert.Equal(t, "remote content", string(content))
	assert.Equal(t, "nacos:namespace-test/group-test/api-custom.yaml", source)
	assert.Equal(t, []vo.ConfigParam{{DataId: "api-custom.yaml", Group: "group-test"}}, fake.calls)
	assert.Equal(t, 1, fake.closed)
}

func TestLoadNacosNeverFallsBack(t *testing.T) {
	for _, tt := range []struct {
		name    string
		content string
		err     error
		want    string
	}{
		{name: "empty content", want: "empty"},
		{name: "whitespace content", content: " \n\t", want: "empty"},
		{name: "SDK failure", err: errors.New("MAY_LEAK_SDK_RESPONSE jwt: secret_value"), want: "sdk"},
		{name: "authentication failure", err: errors.New("403 forbidden username=MAY_LEAK_USER password=MAY_LEAK_PASSWORD"), want: "authentication"},
		{name: "timeout", err: fmt.Errorf("MAY_LEAK_RESPONSE: %w", context.DeadlineExceeded), want: "timed out"},
		{name: "partial content with error", content: "partial YAML", err: errors.New("MAY_LEAK_PARTIAL_RESPONSE"), want: "sdk"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearBootstrapEnv(t)
			t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
			t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", "nacos.example.invalid:8848")
			t.Setenv("BLOWBALL_NACOS_USERNAME", "MAY_LEAK_USER")
			t.Setenv("BLOWBALL_NACOS_PASSWORD", "MAY_LEAK_PASSWORD")
			path := filepath.Join(t.TempDir(), "valid-local.yaml")
			require.NoError(t, os.WriteFile(path, []byte("valid local business config"), 0o600))
			fake := &fakeConfigClient{content: tt.content, err: tt.err}
			content, source, err := load(path, "blowball-api.yaml", func(bootstrap) (configClient, error) { return fake, nil })
			require.Error(t, err)
			assert.Nil(t, content)
			assert.Equal(t, "nacos:public/BLOWBALL/blowball-api.yaml", source)
			assert.Contains(t, err.Error(), source)
			assert.Contains(t, err.Error(), tt.want)
			assert.NotContains(t, fmt.Sprintf("%+v", err), "MAY_LEAK")
			assert.NotContains(t, err.Error(), "secret_value")
			assert.NotContains(t, err.Error(), path)
			assert.NotContains(t, err.Error(), "valid local business config")
			assert.Nil(t, errors.Unwrap(errors.Unwrap(err)), "an unsafe SDK cause must not be retained")
			require.Len(t, fake.calls, 1)
			assert.Equal(t, 1, fake.closed)
			assert.Zero(t, fake.listens)
		})
	}
}

func TestLoadNacosCreationErrorDoesNotExposeCredentials(t *testing.T) {
	clearBootstrapEnv(t)
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", "nacos.example.invalid:8848")
	content, source, err := load("unused.yaml", "blowball-agent.yaml", func(bootstrap) (configClient, error) {
		return nil, errors.New("MAY_LEAK_USER MAY_LEAK_PASSWORD MAY_LEAK_YAML")
	})
	require.Error(t, err)
	assert.Nil(t, content)
	assert.Equal(t, "nacos:public/BLOWBALL/blowball-agent.yaml", source)
	assert.Contains(t, err.Error(), "create")
	assert.Contains(t, err.Error(), source)
	assert.NotContains(t, fmt.Sprintf("%+v", err), "MAY_LEAK")
}

func TestLoadNacosReloadsOnNextInvocationOnly(t *testing.T) {
	clearBootstrapEnv(t)
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", "nacos.example.invalid:8848")
	fake := &fakeConfigClient{content: "version one"}
	factory := func(bootstrap) (configClient, error) { return fake, nil }
	first, _, err := load("unused.yaml", "blowball-api.yaml", factory)
	require.NoError(t, err)
	fake.content = "version two"
	assert.Equal(t, "version one", string(first))
	assert.Len(t, fake.calls, 1)
	second, _, err := load("unused.yaml", "blowball-api.yaml", factory)
	require.NoError(t, err)
	assert.Equal(t, "version two", string(second))
	assert.Len(t, fake.calls, 2)
	assert.Equal(t, 2, fake.closed)
	assert.Zero(t, fake.listens)
}

func TestNacosParamsDisableSnapshotsAndSetTimeout(t *testing.T) {
	silenceNacosLogger()
	cfg := bootstrap{
		host: "nacos.example.invalid", port: 8848, scheme: "https", contextPath: "/custom-nacos",
		namespaceID: "namespace-test", username: "user-test", password: "password-test", timeout: 2500 * time.Millisecond,
	}
	param := nacosParams(cfg)
	require.NotNil(t, param.ClientConfig)
	assert.Equal(t, uint64(2500), param.ClientConfig.TimeoutMs)
	assert.Equal(t, "namespace-test", param.ClientConfig.NamespaceId)
	assert.Equal(t, "user-test", param.ClientConfig.Username)
	assert.Equal(t, "password-test", param.ClientConfig.Password)
	assert.True(t, param.ClientConfig.DisableUseSnapShot)
	assert.True(t, param.ClientConfig.NotLoadCacheAtStart)
	assert.False(t, param.ClientConfig.AppendToStdout)
	assert.True(t, param.ClientConfig.TLSCfg.Appointed)
	assert.True(t, param.ClientConfig.TLSCfg.Enable)
	assert.False(t, param.ClientConfig.TLSCfg.TrustAll)
	require.Len(t, param.ServerConfigs, 1)
	assert.Equal(t, "nacos.example.invalid", param.ServerConfigs[0].IpAddr)
	assert.Equal(t, uint64(8848), param.ServerConfigs[0].Port)
	assert.Equal(t, uint64(9848), param.ServerConfigs[0].GrpcPort)
	assert.Equal(t, "https", param.ServerConfigs[0].Scheme)
	assert.Equal(t, "/custom-nacos", param.ServerConfigs[0].ContextPath)
	assert.Equal(t, "/custom-nacos", param.ClientConfig.ContextPath)

	// v2.3.6 attempts snapshot writes even with DisableUseSnapShot. The configured
	// cache path must not accept these writes, nor allow a previous failover file.
	err := cache.WriteConfigToFile("test-cache-key", param.ClientConfig.CacheDir, "MAY_LEAK_SNAPSHOT")
	assert.Error(t, err)
	_, err = os.Stat(filepath.Join(param.ClientConfig.CacheDir, "test-cache-key"))
	assert.Error(t, err)
}

func TestLoadNacosRealSDKFetch(t *testing.T) {
	clearBootstrapEnv(t)
	server := configsourcetest.NewServer(t, "version one")
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
	t.Setenv("BLOWBALL_NACOS_TIMEOUT", "1s")
	first, source, err := Load("does-not-exist.yaml", "blowball-api.yaml")
	require.NoError(t, err)
	assert.Equal(t, "version one", string(first))
	assert.Equal(t, "nacos:public/BLOWBALL/blowball-api.yaml", source)
	assert.Equal(t, []configsourcetest.Request{{DataID: "blowball-api.yaml", Group: "BLOWBALL"}}, server.Queries())
	server.SetContent("version two")
	assert.Equal(t, "version one", string(first))
	second, _, err := Load("does-not-exist.yaml", "blowball-api.yaml")
	require.NoError(t, err)
	assert.Equal(t, "version two", string(second))
	assert.Len(t, server.Queries(), 2)
}

func TestLoadNacosRealSDKFailureIsSafe(t *testing.T) {
	clearBootstrapEnv(t)
	server := configsourcetest.NewServer(t, "MAY_LEAK_YAML")
	server.SetFailure(403, "MAY_LEAK_PASSWORD authentication failed")
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
	content, source, err := Load("unused.yaml", "blowball-api.yaml")
	require.Error(t, err)
	assert.Nil(t, content)
	assert.Contains(t, err.Error(), source)
	assert.Contains(t, err.Error(), "authentication")
	assert.NotContains(t, fmt.Sprintf("%+v", err), "MAY_LEAK")
	assert.Len(t, server.Queries(), 1)
}

func TestLoadNacosRealSDKRequestTimeout(t *testing.T) {
	clearBootstrapEnv(t)
	server := configsourcetest.NewServer(t, "unused")
	server.BlockQueries()
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
	t.Setenv("BLOWBALL_NACOS_TIMEOUT", "100ms")
	started := time.Now()
	content, _, err := Load("unused.yaml", "blowball-api.yaml")
	require.Error(t, err)
	assert.Nil(t, content)
	assert.Contains(t, err.Error(), "timed out")
	assert.Less(t, time.Since(started), 3*time.Second)
	assert.Len(t, server.Queries(), 1)
}

func TestLoadNacosRejectsHTTPAuthenticationFailure(t *testing.T) {
	for _, tt := range []struct {
		name    string
		status  int
		body    string
		timeout bool
		want    string
	}{
		{name: "forbidden", status: http.StatusForbidden, body: "MAY_LEAK_PASSWORD rejected", want: "authentication"},
		{name: "timeout", timeout: true, want: "timed out"},
		{name: "invalid JSON", status: http.StatusOK, body: "MAY_LEAK_AUTH_BODY", want: "authentication"},
		{name: "missing token", status: http.StatusOK, body: `{}`, want: "authentication"},
		{name: "invalid token ttl", status: http.StatusOK, body: `{"accessToken":"MAY_LEAK_TOKEN","tokenTtl":"not-a-number"}`, want: "authentication"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearBootstrapEnv(t)
			server := configsourcetest.NewServer(t, "otherwise accepted configuration")
			server.SetAuthHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.timeout {
					<-r.Context().Done()
					return
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
			t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
			t.Setenv("BLOWBALL_NACOS_USERNAME", "MAY_LEAK_USER")
			t.Setenv("BLOWBALL_NACOS_PASSWORD", "MAY_LEAK_PASSWORD")
			t.Setenv("BLOWBALL_NACOS_TIMEOUT", "50ms")
			content, source, err := Load("unused.yaml", "blowball-api.yaml")
			require.Error(t, err)
			assert.Nil(t, content)
			assert.Contains(t, err.Error(), source)
			assert.Contains(t, err.Error(), tt.want)
			assert.NotContains(t, fmt.Sprintf("%+v", err), "MAY_LEAK")
			assert.Empty(t, server.Queries(), "a rejected HTTP login must prevent even a permissive gRPC query")
			assert.Equal(t, 1, server.AuthenticationRequests())
		})
	}
}

func TestLoadNacosAuthenticatedSuccessUsesOneLogin(t *testing.T) {
	clearBootstrapEnv(t)
	server := configsourcetest.NewServer(t, "authenticated config")
	server.SetAuthHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "invalid form", http.StatusBadRequest)
			return
		}
		if r.Form.Get("username") != "user-test" || r.Form.Get("password") != "password-test" {
			http.Error(w, "invalid credentials", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"accessToken":"test-token","tokenTtl":18000}`))
	}))
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
	t.Setenv("BLOWBALL_NACOS_USERNAME", "user-test")
	t.Setenv("BLOWBALL_NACOS_PASSWORD", "password-test")
	content, _, err := Load("unused.yaml", "blowball-api.yaml")
	require.NoError(t, err)
	assert.Equal(t, "authenticated config", string(content))
	assert.Equal(t, 1, server.AuthenticationRequests())
	assert.Len(t, server.Queries(), 1)
}

func TestLoadNacosRejectsAuthenticationRedirects(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			clearBootstrapEnv(t)
			var received atomic.Int32
			sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				received.Add(1)
				_, _ = w.Write([]byte(`{"accessToken":"MAY_LEAK_TOKEN","tokenTtl":18000}`))
			}))
			defer sink.Close()
			server := configsourcetest.NewServer(t, "accepted configuration")
			server.SetAuthHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, sink.URL+"/login", status)
			}))
			t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
			t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
			t.Setenv("BLOWBALL_NACOS_USERNAME", "MAY_LEAK_USER")
			t.Setenv("BLOWBALL_NACOS_PASSWORD", "MAY_LEAK_PASSWORD")
			content, _, err := Load("unused.yaml", "blowball-api.yaml")
			assert.Error(t, err)
			assert.Nil(t, content)
			assert.Zero(t, received.Load(), "credentials must never be replayed to a redirect destination")
			assert.Empty(t, server.Queries())
		})
	}
}

func TestNacosParamsBracketIPv6ForHTTPAuthentication(t *testing.T) {
	param := nacosParams(bootstrap{host: "::1", port: 8848, timeout: time.Second})
	assert.Equal(t, "[::1]", param.ServerConfigs[0].IpAddr, "the SDK concatenates IpAddr into HTTP authentication URLs")
}

func TestNacosParamsPreservePositiveSubMillisecondTimeout(t *testing.T) {
	for _, tt := range []struct {
		name    string
		timeout time.Duration
		want    uint64
	}{
		{name: "nanosecond", timeout: time.Nanosecond, want: 1},
		{name: "fractional millisecond", timeout: 1500 * time.Microsecond, want: 2},
		{name: "whole millisecond", timeout: time.Millisecond, want: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, nacosParams(bootstrap{timeout: tt.timeout}).ClientConfig.TimeoutMs)
		})
	}
}
