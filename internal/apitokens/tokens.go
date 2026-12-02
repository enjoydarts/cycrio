package apitokens

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	secretPrefix  = "cycrio_pat_"
	secretBytes   = 32
	maxNameLength = 100
)

var (
	ErrInvalid      = errors.New("invalid API token input")
	ErrUnauthorized = errors.New("API token unauthorized")
	ErrUnavailable  = errors.New("API token store unavailable")
)

type Token struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type Issued struct {
	Token  Token  `json:"token"`
	Secret string `json:"secret"`
}

func GenerateSecret() (string, [sha256.Size]byte) {
	var random [secretBytes]byte
	rand.Read(random[:])
	secret := secretPrefix + base64.RawURLEncoding.EncodeToString(random[:])
	return secret, sha256.Sum256([]byte(secret))
}

func Digest(secret string) ([sha256.Size]byte, error) {
	encoded, ok := strings.CutPrefix(secret, secretPrefix)
	if !ok || len(encoded) != base64.RawURLEncoding.EncodedLen(secretBytes) {
		return [sha256.Size]byte{}, ErrUnauthorized
	}
	var decoded [secretBytes]byte
	if n, err := base64.RawURLEncoding.Strict().Decode(decoded[:], []byte(encoded)); err != nil || n != secretBytes {
		return [sha256.Size]byte{}, ErrUnauthorized
	}
	return sha256.Sum256([]byte(secret)), nil
}

func NormalizeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxNameLength || strings.ContainsRune(name, 0) {
		return "", ErrInvalid
	}
	return name, nil
}
