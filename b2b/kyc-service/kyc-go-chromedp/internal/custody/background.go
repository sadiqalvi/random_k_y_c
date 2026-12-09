package custody

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

var ErrBackgroundLocked = errors.New("CDC already holds the pending registration; original contact verification is required")

type BackgroundRegistration struct {
	ID, Email, Mobile, Phase string
	Expires                  time.Time
}

func backgroundKey(tenant, app string) string { return "background-registration:" + tenant + ":" + app }
func (m *Manager) BackgroundStart(ctx context.Context, tenant, app, email, mobile string) (BackgroundRegistration, bool, error) {
	var result BackgroundRegistration
	created := false
	e := m.Repo.ManagedUpdate(ctx, backgroundKey(tenant, app), func(raw *json.RawMessage) error {
		var v BackgroundRegistration
		_ = json.Unmarshal(*raw, &v)
		if v.ID != "" && v.Email == email && v.Mobile == mobile && v.Phase != "cancelled" && (m.now().Before(v.Expires) || v.Phase == "password_inflight" || v.Phase == "awaiting_otp") {
			result = v
			return nil
		}
		if v.Phase == "password_inflight" || v.Phase == "awaiting_otp" {
			return ErrBackgroundLocked
		}
		result = BackgroundRegistration{ID: Token(), Email: email, Mobile: mobile, Phase: "queued", Expires: m.now().Add(10 * time.Minute)}
		created = true
		*raw = mustBackgroundJSON(result)
		return nil
	})
	return result, created, e
}
func mustBackgroundJSON(v BackgroundRegistration) json.RawMessage { b, _ := json.Marshal(v); return b }

// Contact changes and the worker's password-submit fence share this row lock.
// Once CDC may hold the password, never blindly create another pending identity.
func (m *Manager) BackgroundContactChange(ctx context.Context, tenant, app, path, email, mobile string) error {
	return m.Repo.ManagedUpdate(ctx, backgroundKey(tenant, app), func(raw *json.RawMessage) error {
		var v BackgroundRegistration
		_ = json.Unmarshal(*raw, &v)
		if v.ID == "" || v.Phase == "complete" {
			return nil
		}
		changed := (path != "" && path != "new") || (email != "" && email != v.Email) || (mobile != "" && mobile != v.Mobile)
		if !changed {
			return nil
		}
		if v.Phase == "password_inflight" || v.Phase == "awaiting_otp" {
			return ErrBackgroundLocked
		}
		v.Phase = "cancelled"
		*raw = mustBackgroundJSON(v)
		return nil
	})
}
func (m *Manager) BackgroundAdvance(ctx context.Context, tenant, app, id, email, mobile, phase string) error {
	return m.Repo.ManagedUpdate(ctx, backgroundKey(tenant, app), func(raw *json.RawMessage) error {
		var v BackgroundRegistration
		_ = json.Unmarshal(*raw, &v)
		if v.ID != id || v.Email != email || v.Mobile != mobile || v.Phase == "cancelled" || (!m.now().Before(v.Expires) && phase != "awaiting_otp") {
			return ErrDenied
		}
		if (v.Phase == "password_inflight" && phase == "identity_inflight") || (v.Phase == "awaiting_otp" && phase != "awaiting_otp") {
			return ErrBackgroundLocked
		}
		valid := (phase == "identity_inflight" && (v.Phase == "queued" || v.Phase == "identity_inflight")) || (phase == "password_inflight" && v.Phase == "identity_inflight") || (phase == "awaiting_otp" && (v.Phase == "password_inflight" || v.Phase == "awaiting_otp"))
		if !valid {
			return ErrDenied
		}
		v.Phase = phase
		*raw = mustBackgroundJSON(v)
		return nil
	})
}

// A failed local enqueue has made no CDC request; allow a later challenge to retry.
func (m *Manager) BackgroundQueueFailed(ctx context.Context, tenant, app, id string) {
	_ = m.Repo.ManagedUpdate(ctx, backgroundKey(tenant, app), func(raw *json.RawMessage) error {
		var v BackgroundRegistration
		_ = json.Unmarshal(*raw, &v)
		if v.ID == id && v.Phase == "queued" {
			v.Phase = "cancelled"
			*raw = mustBackgroundJSON(v)
		}
		return nil
	})
}

// Only the worker calls this after CDC accepts both codes. Pending contact locks
// must not survive successful registration and prevent a later verified sign-in.
func (m *Manager) BackgroundCompleted(ctx context.Context, tenant, app string) error {
	return m.Repo.ManagedUpdate(ctx, backgroundKey(tenant, app), func(raw *json.RawMessage) error {
		var v BackgroundRegistration
		_ = json.Unmarshal(*raw, &v)
		if v.ID != "" {
			v.Phase = "complete"
			*raw = mustBackgroundJSON(v)
		}
		return nil
	})
}
