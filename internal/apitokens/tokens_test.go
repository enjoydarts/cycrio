package apitokens

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestGenerateSecretHasProjectMarkerAndVerifiableDigest(t *testing.T) {
	first, firstDigest := GenerateSecret()
	second, secondDigest := GenerateSecret()
	if first == second {
		t.Fatal("two independently issued secrets are identical")
	}
	for secret, digest := range map[string][sha256.Size]byte{first: firstDigest, second: secondDigest} {
		encoded, ok := strings.CutPrefix(secret, "cycrio_pat_")
		decoded, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
		if !ok || err != nil || len(decoded) != 32 {
			t.Fatal("secret must contain the project marker and 32 encoded bytes")
		}
		got, err := Digest(secret)
		if err != nil || got != digest || got != sha256.Sum256([]byte(secret)) {
			t.Fatal("issued secret does not match its digest", err)
		}
	}
}

func TestDigestRejectsMalformedSecrets(t *testing.T) {
	canonical := "cycrio_pat_" + strings.Repeat("A", 43)
	malformed := []string{
		"", canonical[1:], canonical + "=", canonical + "\n",
		canonical[:len(canonical)-1], canonical[:len(canonical)-1] + "B",
		canonical[:len(canonical)-1] + "+", canonical[:len(canonical)-1] + "\n",
	}
	for index, secret := range malformed {
		if _, err := Digest(secret); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("malformed secret %d: %v", index, err)
		}
	}
}

func TestNormalizeName(t *testing.T) {
	for _, name := range []string{"", " \u3000 ", strings.Repeat("契", 101), "n\x00ame", "\xff"} {
		if _, err := NormalizeName(name); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted invalid name %q: %v", name, err)
		}
	}
	max := strings.Repeat("契", 100)
	for input, want := range map[string]string{"  手元のスクリプト\u3000": "手元のスクリプト", max: max} {
		if got, err := NormalizeName(input); err != nil || got != want {
			t.Errorf("NormalizeName(%q) = %q, %v", input, got, err)
		}
	}
}
