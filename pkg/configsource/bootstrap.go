package configsource

import (
	"cmp"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type bootstrap struct {
	enabled     bool
	host        string
	port        uint64
	scheme      string
	contextPath string
	namespaceID string
	group       string
	dataID      string
	username    string
	password    string
	timeout     time.Duration
}

func bootstrapFromEnv(defaultDataID string) (bootstrap, error) {
	var cfg bootstrap
	if value := os.Getenv("BLOWBALL_NACOS_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return cfg, fmt.Errorf("BLOWBALL_NACOS_ENABLED: must be a boolean")
		}
		cfg.enabled = enabled
	}
	if !cfg.enabled {
		return cfg, nil
	}

	addr := strings.TrimSpace(os.Getenv("BLOWBALL_NACOS_SERVER_ADDR"))
	if addr == "" {
		return cfg, fmt.Errorf("BLOWBALL_NACOS_SERVER_ADDR: required when Nacos is enabled")
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || strings.ContainsAny(host, "/@,?#") || strings.ContainsFunc(host, unicode.IsSpace) {
		return cfg, fmt.Errorf("BLOWBALL_NACOS_SERVER_ADDR: must be a single host:port without a URL or credentials")
	}
	cfg.port, err = strconv.ParseUint(port, 10, 16)
	if err != nil || cfg.port == 0 {
		return cfg, fmt.Errorf("BLOWBALL_NACOS_SERVER_ADDR: port must be in 1..65535")
	}
	cfg.host = host
	cfg.scheme = cmp.Or(os.Getenv("BLOWBALL_NACOS_SCHEME"), "http")
	if cfg.scheme != "http" && cfg.scheme != "https" {
		return cfg, fmt.Errorf("BLOWBALL_NACOS_SCHEME: must be http or https")
	}
	cfg.contextPath = cmp.Or(os.Getenv("BLOWBALL_NACOS_CONTEXT_PATH"), "/nacos")
	if !strings.HasPrefix(cfg.contextPath, "/") || strings.ContainsAny(cfg.contextPath, "?#") || strings.ContainsFunc(cfg.contextPath, unicode.IsControl) {
		return cfg, fmt.Errorf("BLOWBALL_NACOS_CONTEXT_PATH: must be an absolute URL path without a query or fragment")
	}
	cfg.namespaceID = os.Getenv("BLOWBALL_NACOS_NAMESPACE_ID")
	cfg.group = cmp.Or(os.Getenv("BLOWBALL_NACOS_GROUP"), "BLOWBALL")
	cfg.dataID = cmp.Or(os.Getenv("BLOWBALL_NACOS_DATA_ID"), defaultDataID)
	cfg.username = os.Getenv("BLOWBALL_NACOS_USERNAME")
	cfg.password = os.Getenv("BLOWBALL_NACOS_PASSWORD")
	cfg.timeout, err = time.ParseDuration(cmp.Or(os.Getenv("BLOWBALL_NACOS_TIMEOUT"), "10s"))
	if err != nil || cfg.timeout <= 0 {
		return cfg, fmt.Errorf("BLOWBALL_NACOS_TIMEOUT: must be a positive duration")
	}
	return cfg, nil
}

func (c bootstrap) description() string {
	source := "nacos:" + cmp.Or(c.namespaceID, "public") + "/" + c.group + "/" + c.dataID
	quoted := strconv.Quote(source)
	return quoted[1 : len(quoted)-1]
}
