package api

import (
	"context"
	"encoding/json"

	"github.com/pypsx/kyc-go-chromedp/internal/store"
)

// managedRead reads one managed-state value without writing it, where the store
// can (store.ManagedReader). The fallback is the old read through ManagedUpdate.
// Why (P2-3, 2026-11-29): isSealed, uiMetadata and the Elements index read through
// ManagedUpdate, which inserts the key and locks the row; every application read
// and every frame request wrote a row, and any key could create rows for ids that
// do not exist.
func (s *Server) managedRead(ctx context.Context, key string) (json.RawMessage, error) {
	if r, ok := s.st.(store.ManagedReader); ok {
		return r.ManagedGet(ctx, key)
	}
	repo, ok := s.st.(store.ManagedRepository)
	if !ok {
		return nil, store.ErrNotFound
	}
	var out json.RawMessage
	e := repo.ManagedUpdate(ctx, key, func(raw *json.RawMessage) error {
		out = append(json.RawMessage(nil), (*raw)...)
		return nil
	})
	return out, e
}
