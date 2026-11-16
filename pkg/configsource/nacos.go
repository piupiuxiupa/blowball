package configsource

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nacos-group/nacos-sdk-go/v2/clients/config_client"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/nacos_client"
	"github.com/nacos-group/nacos-sdk-go/v2/common/constant"
	"github.com/nacos-group/nacos-sdk-go/v2/common/http_agent"
	nacoslogger "github.com/nacos-group/nacos-sdk-go/v2/common/logger"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"go.uber.org/zap"
)

type configClient interface {
	GetConfig(vo.ConfigParam) (string, error)
	CloseClient()
}

var silenceNacosLogger = sync.OnceFunc(func() {
	// SDK errors and cache-write logs can contain credentials or full content.
	// Only the source loader's classified errors cross the application boundary.
	nacoslogger.SetLogger(&nacoslogger.NacosLogger{SugaredLogger: zap.NewNop().Sugar()})
})

func configParam(cfg bootstrap) vo.ConfigParam {
	return vo.ConfigParam{DataId: cfg.dataID, Group: cfg.group}
}

func nacosParams(cfg bootstrap) vo.NacosClientParam {
	// Round up: a positive sub-millisecond duration must not become the SDK's
	// zero-value 10-second default.
	timeoutMs := uint64(cfg.timeout / time.Millisecond)
	if cfg.timeout%time.Millisecond != 0 {
		timeoutMs++
	}
	host := cfg.host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return vo.NacosClientParam{
		ClientConfig: &constant.ClientConfig{
			TimeoutMs: timeoutMs, NamespaceId: cfg.namespaceID, ContextPath: cfg.contextPath,
			Username: cfg.username, Password: cfg.password,
			// v2.3.6 writes snapshots even with DisableUseSnapShot and probes
			// failover files before fetching. A non-directory blocks both.
			CacheDir: os.DevNull, LogDir: os.DevNull, LogLevel: "error",
			DisableUseSnapShot: true, NotLoadCacheAtStart: true,
			TLSCfg: constant.TLSConfig{Appointed: true, Enable: cfg.scheme == "https"},
		},
		ServerConfigs: []constant.ServerConfig{{
			IpAddr: host, Port: cfg.port, GrpcPort: cfg.port + 1000,
			Scheme: cfg.scheme, ContextPath: cfg.contextPath,
		}},
	}
}

func newNacosClient(cfg bootstrap) (configClient, error) {
	silenceNacosLogger()
	param := nacosParams(cfg)
	client := &nacos_client.NacosClient{}
	if err := client.SetClientConfig(*param.ClientConfig); err != nil {
		return nil, err
	}
	if err := client.SetServerConfig(param.ServerConfigs); err != nil {
		return nil, err
	}
	// HTTPS URLs use net/http's verified system-root transport. Do not enable
	// the SDK HTTP TLS helper: v2.3.6 skips verification without a CA file.
	if err := client.SetHttpAgent(&http_agent.HttpAgent{}); err != nil {
		return nil, err
	}
	return config_client.NewConfigClient(client)
}

func safeSDKError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("request timed out")
	}
	if networkErr, ok := errors.AsType[net.Error](err); ok && networkErr.Timeout() {
		return errors.New("request timed out")
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "timeout"), strings.Contains(message, "deadline exceeded"):
		return errors.New("request timed out")
	case strings.Contains(message, "403"), strings.Contains(message, "401"), strings.Contains(message, "forbidden"), strings.Contains(message, "auth"):
		return errors.New("authentication or authorization failed")
	default:
		// Never retain arbitrary server/SDK messages or their error chain: they
		// may echo passwords, access tokens, or the entire configuration.
		return errors.New("nacos sdk connection or acquisition failed")
	}
}
