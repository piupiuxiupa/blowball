package agentserver

import (
	"context"
	"fmt"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/sessionlog"
	dorisstore "github.com/lush/blowball/pkg/store/doris"
	localstore "github.com/lush/blowball/pkg/store/local"
	redisstore "github.com/lush/blowball/pkg/store/redis"
)

type sessionLogBackend struct {
	sink    sessionlog.Sink
	writer  *localstore.SessionLogWriter
	flusher *sessionlog.DorisFlusher
}

func newSessionLogBackend(cfg config.SessionLoggingConfig, dataDir string, redisStore *redisstore.Store) (*sessionLogBackend, error) {
	backend := &sessionLogBackend{}
	switch cfg.Backend {
	case "", config.SessionLoggingBackendLocal:
		writer, err := localstore.NewSessionLogWriter(dataDir)
		if err != nil {
			return nil, err
		}
		writer.Start()
		backend.sink, backend.writer = writer, writer
		return backend, nil
	case config.SessionLoggingBackendDoris:
		if redisStore == nil {
			return nil, fmt.Errorf("session logging doris backend requires Redis")
		}
		notify := make(chan struct{}, 1)
		loader := dorisstore.NewStreamLoader(dorisstore.Config{
			Endpoint: cfg.Doris.Endpoint, Database: cfg.Doris.Database,
			Username: cfg.Doris.Username, Password: cfg.Doris.Password,
		})
		backend.flusher = sessionlog.NewDorisFlusher(redisStore, loader, "", notify)
		backend.flusher.Start()
		backend.sink = sessionlog.SinkFunc(func(ctx context.Context, event model.SessionLogEvent) error {
			if err := redisStore.PushSessionLog(ctx, event); err != nil {
				return err
			}
			select {
			case notify <- struct{}{}:
			default:
			}
			return nil
		})
		return backend, nil
	default:
		return nil, fmt.Errorf("unknown session logging backend %q", cfg.Backend)
	}
}

func (b *sessionLogBackend) Close() {
	if b == nil {
		return
	}
	if b.flusher != nil {
		b.flusher.Close()
	}
	if b.writer != nil {
		b.writer.Close()
	}
}
