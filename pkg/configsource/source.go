// Package configsource selects and acquires startup configuration content.
// YAML parsing and service validation belong to the consuming config packages.
package configsource

import (
	"fmt"
	"os"
	"strings"
)

// Load returns startup configuration bytes and a safe source description.
// With Nacos disabled it reads path; with Nacos enabled path is never read.
func Load(path, defaultDataID string) ([]byte, string, error) {
	return load(path, defaultDataID, newNacosClient)
}

func load(path, defaultDataID string, newClient func(bootstrap) (configClient, error)) ([]byte, string, error) {
	cfg, err := bootstrapFromEnv(defaultDataID)
	if err != nil {
		return nil, "", err
	}
	if !cfg.enabled {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, path, fmt.Errorf("read config %q: %w", path, err)
		}
		return data, path, nil
	}

	source := cfg.description()
	client, err := newClient(cfg)
	if err != nil {
		return nil, source, fmt.Errorf("create config client for %q: %w", source, safeSDKError(err))
	}
	defer client.CloseClient()
	content, err := client.GetConfig(configParam(cfg))
	if err != nil {
		return nil, source, fmt.Errorf("get config %q: %w", source, safeSDKError(err))
	}
	if strings.TrimSpace(content) == "" {
		return nil, source, fmt.Errorf("get config %q: empty content", source)
	}
	return []byte(content), source, nil
}
