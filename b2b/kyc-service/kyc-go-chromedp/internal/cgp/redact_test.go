package cgp

import (
	"strings"
	"testing"
)

func TestRedactBody_ItemForm(t *testing.T) {
	body := `{"pageItems":{"itemsToSubmit":[{"n":"P9999_USERNAME","v":"4210100000011"},{"n":"P9999_PASSWORD","v":"Sup3rSecret!"}]}}`
	got := RedactBody(body)
	if strings.Contains(got, "Sup3rSecret!") {
		t.Fatalf("password leaked: %s", got)
	}
	if !strings.Contains(got, `"n":"P9999_PASSWORD","v":"***"`) {
		t.Fatalf("password not masked as expected: %s", got)
	}
	if !strings.Contains(got, "4210100000011") {
		t.Fatalf("non-secret username should be preserved: %s", got)
	}
}

func TestRedactBody_KeyForm(t *testing.T) {
	body := `{"P9999_PASSWORD":"hunter2","P86_OTP":"123456","P63_CNIC":"4210100000011"}`
	got := RedactBody(body)
	for _, secret := range []string{"hunter2", "123456"} {
		if strings.Contains(got, secret) {
			t.Fatalf("secret %q leaked: %s", secret, got)
		}
	}
	if !strings.Contains(got, "4210100000011") {
		t.Fatalf("CNIC (non-secret) should be preserved: %s", got)
	}
}

func TestRedactValue(t *testing.T) {
	if RedactValue("anything") != "***" {
		t.Fatal("value not masked")
	}
	if RedactValue("") != "" {
		t.Fatal("empty should stay empty")
	}
}
