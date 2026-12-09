package cdcmap

import "context"

type snapshotKey struct{}

// WithSnapshot pins a job's already loaded version. It never changes a global
// pointer; concurrent jobs may safely use different immutable versions.
func WithSnapshot(ctx context.Context, s *Snapshot) context.Context {
	if s == nil {
		panic("nil CDC snapshot")
	}
	return context.WithValue(ctx, snapshotKey{}, s)
}

func FromContext(ctx context.Context) *Snapshot {
	if s, ok := ctx.Value(snapshotKey{}).(*Snapshot); ok {
		return s
	}
	return Baseline()
}

type answersKey struct{}

// WithAnswers carries the person's answers to questions CDC added (draft
// sections "observed:*", keyed by CDC name) for the worker's submits. Only
// fields the pinned map marks "ask" use them (owner, 2026-10-30).
func WithAnswers(ctx context.Context, answers map[string]string) context.Context {
	if len(answers) == 0 {
		return ctx
	}
	copy := make(map[string]string, len(answers))
	for k, v := range answers {
		copy[k] = v
	}
	return context.WithValue(ctx, answersKey{}, copy)
}

func AnswersFrom(ctx context.Context) map[string]string {
	a, _ := ctx.Value(answersKey{}).(map[string]string)
	return a
}
