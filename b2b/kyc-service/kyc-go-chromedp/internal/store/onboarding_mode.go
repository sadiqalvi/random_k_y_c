package store

import (
	"context"
	_ "embed"
)

//go:embed migrations/0028_onboarding_mode.sql
var onboardingModeSQL string

// Onboarding modes (migration 0028, F21). "" is not recorded (rows before 0028).
const (
	ModePlain  = "plain"
	ModeSealed = "sealed"
	ModeHosted = "hosted"
)

// OnboardingModes is implemented by Postgres and Memory; kyc-api is its only writer.
// An optional interface, so every Store fake keeps compiling.
type OnboardingModes interface {
	// SetOnboardingMode records mode; a sealed or hosted application never goes back
	// to plain (once pyPSX's email code applies, it keeps applying).
	SetOnboardingMode(ctx context.Context, tenant, id, mode string) error
}

func validMode(m string) bool { return m == ModePlain || m == ModeSealed || m == ModeHosted }

func (p *Postgres) SetOnboardingMode(ctx context.Context, tenant, id, mode string) error {
	if !validMode(mode) {
		return nil
	}
	tag, err := p.pool.Exec(ctx, `UPDATE kyc_applications SET onboarding_mode=$3, updated_at=now()
		WHERE id=$1 AND tenant=$2 AND ($3 <> 'plain' OR onboarding_mode IS NULL OR onboarding_mode = 'plain')`, id, tenant, mode)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		if _, err := p.GetApplication(ctx, tenant, id); err != nil {
			return err
		}
	}
	return nil
}

func (m *Memory) SetOnboardingMode(_ context.Context, tenant, id, mode string) error {
	if !validMode(mode) {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.apps[id]
	if !ok || a.Tenant != tenant {
		return ErrNotFound
	}
	if mode == ModePlain && a.OnboardingMode != "" && a.OnboardingMode != ModePlain {
		return nil
	}
	a.OnboardingMode = mode
	m.apps[id] = a
	return nil
}
