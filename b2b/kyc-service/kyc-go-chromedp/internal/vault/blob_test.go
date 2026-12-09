package vault

import (
	"bytes"
	"context"
	"testing"
)

func TestBlobSealerRoundTripAndBinding(t *testing.T) {
	kms, err := NewLocalKMS("blob-test-master-secret-0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	b := NewBlobSealer(kms)
	ctx := context.Background()
	file := []byte("%PDF-1.4 cnic front")
	sealed, err := b.Seal(ctx, []byte("doc\x00t1\x00app1\x00cnic_front"), file)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, file) {
		t.Fatal("sealed file holds the plain bytes")
	}
	got, err := b.Open(ctx, []byte("doc\x00t1\x00app1\x00cnic_front"), sealed)
	if err != nil || !bytes.Equal(got, file) {
		t.Fatalf("round trip: %v", err)
	}
	if _, err := b.Open(ctx, []byte("doc\x00t1\x00app2\x00cnic_front"), sealed); err == nil {
		t.Fatal("a file opened for another application")
	}
}
