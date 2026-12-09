package store

import (
	"context"
	"testing"
)

const agreement = "I agree to the CDC terms of registration and the account opening rules of the portal."

func TestConsentReferenceNeedsTwoApplications(t *testing.T) {
	ctx, m := context.Background(), NewMemory()
	if NoteConsentText(ctx, m, "66", "app-1", agreement, "v1") {
		t.Fatal("one application must not publish a reference")
	}
	if NoteConsentText(ctx, m, "66", "app-1", agreement, "v1") {
		t.Fatal("the same application twice must not publish a reference")
	}
	if !NoteConsentText(ctx, m, "66", "app-2", agreement, "v1") {
		t.Fatal("two applications reading the same text publish it")
	}
	if ref, ok := GetConsentReference(ctx, m, "66"); !ok || ref.Version != "v1" || ref.Text != agreement {
		t.Fatalf("reference = %+v %v", ref, ok)
	}
}

func TestConsentReferenceRefusesPersonalData(t *testing.T) {
	ctx, m := context.Background(), NewMemory()
	for _, text := range []string{agreement + " CNIC 35202-1234567-1", agreement + " a@b.pk", agreement + " 03001234567"} {
		NoteConsentText(ctx, m, "66", "app-1", text, "p")
		NoteConsentText(ctx, m, "66", "app-2", text, "p")
	}
	if _, ok := GetConsentReference(ctx, m, "66"); ok {
		t.Fatal("text with personal data became a reference")
	}
}
