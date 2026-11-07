package secrets

import (
	"errors"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestPassInKeychain(t *testing.T) {
	keyring.MockInit()
	if _, err := GetPass(); !errors.Is(err, ErrNoPass) {
		t.Fatalf("empty keychain: %v", err)
	}
	for _, bad := range []string{"", "hello", "v4.local.abc", "v4.public.a b"} {
		var ve *ValidationError
		if err := SetPass(bad); !errors.As(err, &ve) {
			t.Errorf("SetPass(%q) = %v", bad, err)
		}
	}
	if err := SetPass("  v4.public.abc.def\n"); err != nil {
		t.Fatal(err)
	}
	if p, err := GetPass(); err != nil || p != "v4.public.abc.def" {
		t.Fatalf("GetPass = %q, %v", p, err)
	}
	if err := ClearPass(); err != nil {
		t.Fatal(err)
	}
	if err := ClearPass(); err != nil {
		t.Errorf("clearing twice: %v", err)
	}
	if _, err := GetPass(); !errors.Is(err, ErrNoPass) {
		t.Errorf("after clear: %v", err)
	}
}
