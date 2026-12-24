package cmd

import (
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestVerifyGoogleToken(t *testing.T) {
	good, _ := rsa.GenerateKey(rand.Reader, 2048)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	fetches := 0
	keys := &googleKeys{fetch: func() (map[string]*rsa.PublicKey, time.Duration, error) {
		fetches++
		return map[string]*rsa.PublicKey{"k1": &good.PublicKey}, time.Hour, nil
	}}
	token := func(key *rsa.PrivateKey, kid string, change func(jwt.MapClaims)) string {
		c := jwt.MapClaims{"iss": "https://accounts.google.com", "aud": "me", "sub": "123", "email": "A@example.com", "email_verified": true, "exp": time.Now().Add(time.Hour).Unix()}
		if change != nil {
			change(c)
		}
		tok := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
		tok.Header["kid"] = kid
		s, err := tok.SignedString(key)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	c, err := verifyGoogleToken(token(good, "k1", nil), "me", keys)
	if err != nil || c.Subject != "123" {
		t.Fatalf("valid token refused: %v", err)
	}
	hs := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"iss": "accounts.google.com", "aud": "me", "sub": "1", "email": "a@b.c", "email_verified": true, "exp": time.Now().Add(time.Hour).Unix()})
	hs.Header["kid"] = "k1"
	forged, _ := hs.SignedString([]byte("x"))
	for name, raw := range map[string]string{
		"signed by someone else": token(other, "k1", nil),
		"unknown key":            token(good, "k2", nil),
		"another app":            token(good, "k1", func(c jwt.MapClaims) { c["aud"] = "other" }),
		"wrong issuer":           token(good, "k1", func(c jwt.MapClaims) { c["iss"] = "https://evil.example" }),
		"expired":                token(good, "k1", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() }),
		"no expiry":              token(good, "k1", func(c jwt.MapClaims) { delete(c, "exp") }),
		"unverified email":       token(good, "k1", func(c jwt.MapClaims) { c["email_verified"] = false }),
		"HMAC":                   forged,
		"garbage":                "a.b.c",
	} {
		if _, err := verifyGoogleToken(raw, "me", keys); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if fetches != 1 {
		t.Errorf("made-up key ids must not trigger refetches, fetched %d times", fetches)
	}
	down := &googleKeys{fetch: func() (map[string]*rsa.PublicKey, time.Duration, error) { return nil, 0, errors.New("offline") }}
	if _, err := verifyGoogleToken(token(good, "k1", nil), "me", down); err == nil {
		t.Error("no keys must mean no sign-in")
	}
}
