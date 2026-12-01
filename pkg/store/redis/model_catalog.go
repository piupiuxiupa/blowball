package redis

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/lush/blowball/pkg/modelcatalog"
)

// ModelCatalogSnapshotKey is the single, non-expiring startup publication key.
const ModelCatalogSnapshotKey = "model_catalog:snapshot"

// PublishModelCatalog atomically replaces the published snapshot. The payload
// contains catalog metadata only; gateway and user credentials never enter it.
func (s *Store) PublishModelCatalog(ctx context.Context, snapshot modelcatalog.Snapshot) error {
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return fmt.Errorf("encode model catalog snapshot: %w", err)
	}
	logCmd(ctx, "model_catalog.publish", ModelCatalogSnapshotKey)
	if err := s.client.Set(ctx, ModelCatalogSnapshotKey, payload, 0).Err(); err != nil {
		return fmt.Errorf("publish model catalog snapshot: %w", err)
	}
	return nil
}
