package store

import (
	"context"
	"errors"

	"github.com/pypsx/kyc-go-chromedp/internal/cdcmap"
)

// CDCMaps is internal worker infrastructure, never a partner mutation API.
// Proof executes outside the transaction; activation is a compare-and-swap.
type CDCMaps interface {
	SaveProvenCDCMap(context.Context, *cdcmap.Snapshot, func(context.Context, *cdcmap.Snapshot) error) error
	LoadCDCMap(context.Context, string) (*cdcmap.Snapshot, error)
	ActivateCDCMap(context.Context, string, string) error
	PinClaimedCDCJob(context.Context, string, string, int) (string, error)
}

type memoryCDCMaps struct {
	active, previous string
	versions         map[string][]byte
}

func (m *Memory) cdcMapsLocked() *memoryCDCMaps {
	if m.cdcMaps == nil {
		s := cdcmap.Baseline()
		m.cdcMaps = &memoryCDCMaps{active: s.Version(), versions: map[string][]byte{s.Version(): s.Encode()}}
	}
	return m.cdcMaps
}

func (m *Memory) SaveProvenCDCMap(ctx context.Context, s *cdcmap.Snapshot, verify func(context.Context, *cdcmap.Snapshot) error) error {
	if s == nil || verify == nil {
		return errors.New("CDC map needs independent proof")
	}
	if err := verify(ctx, s); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cdcMapsLocked().versions[s.Version()] = s.Encode()
	return nil
}
func (m *Memory) LoadCDCMap(_ context.Context, version string) (*cdcmap.Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.cdcMapsLocked()
	if version == "" {
		version = state.active
	}
	raw, ok := state.versions[version]
	if !ok {
		return nil, ErrNotFound
	}
	return cdcmap.DecodeArtifact(raw)
}
func (m *Memory) ActivateCDCMap(_ context.Context, expected, version string) error {
	if expected == version {
		return ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.cdcMapsLocked()
	if s.active != expected {
		return ErrConflict
	}
	if _, ok := s.versions[version]; !ok {
		return ErrNotFound
	}
	if s.active != version {
		s.previous, s.active = s.active, version
	}
	// Every older map's open changes close, not only the one replaced: the walk on
	// the new map raises again whatever CDC still shows (2026-11-12: changes on a map
	// two releases back stayed open for days).
	for id, c := range m.cdcWatchLocked().changes {
		if c.version != version {
			c.resolved = true
			m.cdcWatchLocked().changes[id] = c
		}
	}
	m.resumeCDCLocked(version)
	return nil
}
func (m *Memory) PinClaimedCDCJob(_ context.Context, id, worker string, attempt int) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.claimedBy(id, worker, attempt)
	if !ok {
		return "", ErrConflict
	}
	if j.CDCMapVersion == "" {
		j.CDCMapVersion = m.cdcMapsLocked().active
		m.jobs[id] = j
	}
	return j.CDCMapVersion, nil
}
