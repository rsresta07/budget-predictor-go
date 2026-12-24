package cmd

import (
	"budget-predictor/db"
	"crypto/rsa"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
)

const googleCertsURL = "https://www.googleapis.com/oauth2/v3/certs"

func googleClientID() string { return strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID")) }

// googleClaims is the part of a Google ID token we use.
type googleClaims struct {
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
	jwt.RegisteredClaims
}

// googleKeys caches Google's signing keys for as long as Google says they are fresh.
type googleKeys struct {
	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	expires time.Time
	fetched time.Time
	fetch   func() (map[string]*rsa.PublicKey, time.Duration, error)
}

var signingKeys = &googleKeys{fetch: fetchGoogleKeys}

// minKeyRefetch stops tokens with made-up key ids from making us hammer Google.
const minKeyRefetch = time.Minute

func (g *googleKeys) get(kid string) (*rsa.PublicKey, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	k, ok := g.keys[kid]
	if ok && now.Before(g.expires) {
		return k, nil
	}
	if now.Sub(g.fetched) >= minKeyRefetch || now.After(g.expires) {
		keys, ttl, err := g.fetch()
		if err != nil {
			return nil, fmt.Errorf("could not load Google's keys: %w", err)
		}
		g.keys, g.fetched, g.expires = keys, now, now.Add(ttl)
	}
	if k, ok := g.keys[kid]; ok {
		return k, nil
	}
	return nil, errors.New("unknown signing key")
}

var maxAgePattern = regexp.MustCompile(`max-age=(\d+)`)

func fetchGoogleKeys() (map[string]*rsa.PublicKey, time.Duration, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	res, err := client.Get(googleCertsURL)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("status %d", res.StatusCode)
	}
	var doc struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(res.Body).Decode(&doc); err != nil {
		return nil, 0, err
	}
	out := map[string]*rsa.PublicKey{}
	for _, k := range doc.Keys {
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if k.Kty != "RSA" || errN != nil || errE != nil {
			continue
		}
		out[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(out) == 0 {
		return nil, 0, errors.New("no usable keys")
	}
	ttl := time.Hour
	if m := maxAgePattern.FindStringSubmatch(res.Header.Get("Cache-Control")); m != nil {
		if s, err := strconv.Atoi(m[1]); err == nil && s > 0 {
			ttl = time.Duration(s) * time.Second
		}
	}
	return out, ttl, nil
}

// verifyGoogleToken checks signature, audience, issuer, expiry and that Google verified the email.
func verifyGoogleToken(raw, clientID string, keys *googleKeys) (*googleClaims, error) {
	claims := &googleClaims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(t *jwt.Token) (interface{}, error) {
		kid, _ := t.Header["kid"].(string)
		return keys.get(kid)
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithAudience(clientID),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(30*time.Second),
	)
	if err != nil {
		return nil, err
	}
	if claims.Issuer != "accounts.google.com" && claims.Issuer != "https://accounts.google.com" {
		return nil, errors.New("wrong issuer")
	}
	if claims.Subject == "" || claims.Email == "" || !claims.EmailVerified {
		return nil, errors.New("this Google account has no verified email")
	}
	return claims, nil
}

// AuthConfigHandler gives the sign-in page the public client id, so it is configured in one place.
func AuthConfigHandler(c echo.Context) error {
	return c.JSON(http.StatusOK, map[string]string{"google_client_id": googleClientID()})
}

// GoogleLoginHandler is the only way in: the first sign-in creates the account, and an account that
// already exists under the same (Google-verified) email is linked to it with all its data.
func GoogleLoginHandler(c echo.Context) error {
	clientID := googleClientID()
	if clientID == "" {
		return c.JSON(http.StatusServiceUnavailable, map[string]string{"error": "Google sign-in is not set up on this server yet (GOOGLE_CLIENT_ID is missing)."})
	}
	var req struct {
		Credential string `json:"credential"`
	}
	if err := c.Bind(&req); err != nil || req.Credential == "" {
		return bad(c, "missing Google credential")
	}
	claims, err := verifyGoogleToken(req.Credential, clientID, signingKeys)
	if err != nil {
		log.Printf("google sign-in rejected: %v", err)
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Google sign-in could not be verified. Please try again."})
	}
	userID, created, err := upsertGoogleUser(claims)
	if errors.Is(err, errEmailLinked) {
		return c.JSON(http.StatusConflict, map[string]string{"error": err.Error()})
	}
	if err != nil {
		return fail(c, err)
	}
	if created {
		db.SeedStarterCategories(userID)
	}
	if err := startSession(c, userID); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"user_id": userID, "email": claims.Email, "name": claims.Name, "picture": claims.Picture})
}

var errEmailLinked = errors.New("this email already belongs to an account linked to a different Google login")

func upsertGoogleUser(g *googleClaims) (id string, created bool, err error) {
	email := strings.ToLower(strings.TrimSpace(g.Email))
	// Google's subject id is permanent, an email is not, so it decides first. The stored email is left
	// alone here: it may have been taken by another account since.
	err = db.DB.Get(&id, `UPDATE users SET name = $2, picture = $3 WHERE google_sub = $1 RETURNING id`, g.Subject, g.Name, g.Picture)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return id, false, err
	}
	// The old password is dropped on linking: whoever set it never proved they owned the email.
	err = db.DB.Get(&id, `UPDATE users SET google_sub = $1, name = $2, picture = $3, password_hash = NULL
		WHERE LOWER(email) = $4 AND google_sub IS NULL RETURNING id`, g.Subject, g.Name, g.Picture, email)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return id, false, err
	}
	err = db.DB.Get(&id, `INSERT INTO users (email, google_sub, name, picture) VALUES ($1, $2, $3, $4)
		ON CONFLICT (email) DO NOTHING RETURNING id`, email, g.Subject, g.Name, g.Picture)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, errEmailLinked
	}
	return id, err == nil, err
}
