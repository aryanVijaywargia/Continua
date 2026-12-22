package signin

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	// clockSkew is how far the clocks of OpenAI and of this machine can differ.
	clockSkew  = 5 * time.Second
	minKeyBits = 2048
)

// identity is who signed in, from a checked ID token.
type identity struct {
	Subject string `json:"sub"`
	Email   string `json:"email"`
}

type idClaims struct {
	identity
	Issuer   string          `json:"iss"`
	Audience json.RawMessage `json:"aud"`
	Party    string          `json:"azp"`
	Expires  int64           `json:"exp"`
	Issued   int64           `json:"iat"`
	Nonce    string          `json:"nonce"`
}

// checkIDToken checks that OpenAI signed token for this client and this attempt.
func checkIDToken(ctx context.Context, issuer, token, clientID, nonce string) (identity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return identity{}, errors.New("the ID token is not a signed token")
	}
	var header struct {
		Algorithm string `json:"alg"`
		KeyID     string `json:"kid"`
	}
	var claims idClaims
	if err := errors.Join(decodePart(parts[0], &header), decodePart(parts[1], &claims)); err != nil {
		return identity{}, fmt.Errorf("read the ID token: %w", err)
	}
	if header.Algorithm != "RS256" || header.KeyID == "" {
		return identity{}, errors.New("the ID token has no RS256 signature with a key ID")
	}
	key, err := signingKey(ctx, issuer, header.KeyID)
	if err != nil {
		return identity{}, err
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return identity{}, fmt.Errorf("read the signature of the ID token: %w", err)
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], signature); err != nil {
		return identity{}, fmt.Errorf("the signature of the ID token: %w", err)
	}
	return claims.identity, claims.check(issuer, clientID, nonce)
}

func (c *idClaims) check(issuer, clientID, nonce string) error {
	var audiences []string
	if json.Unmarshal(c.Audience, &audiences) != nil {
		audiences = make([]string, 1)
		if err := json.Unmarshal(c.Audience, &audiences[0]); err != nil {
			return fmt.Errorf("read the audience of the ID token: %w", err)
		}
	}
	now := time.Now()
	switch {
	case c.Issuer != issuer:
		return errors.New("the ID token is from another issuer")
	case !slices.Contains(audiences, clientID), len(audiences) > 1 && c.Party != clientID, c.Party != "" && c.Party != clientID:
		return errors.New("the ID token is for another client")
	case subtle.ConstantTimeCompare([]byte(c.Nonce), []byte(nonce)) != 1:
		return errors.New("the ID token is for another sign-in")
	case c.Subject == "":
		return errors.New("the ID token names no user")
	case !now.Before(time.Unix(c.Expires, 0).Add(clockSkew)), now.Add(clockSkew).Before(time.Unix(c.Issued, 0)):
		return errors.New("the ID token is not valid now: check the clock of this machine")
	}
	return nil
}

func decodePart(part string, into any) error {
	data, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, into)
}

// signingKey returns the public key keyID of the issuer.
func signingKey(ctx context.Context, issuer, keyID string) (*rsa.PublicKey, error) {
	var set struct {
		Keys []struct {
			Type      string `json:"kty"`
			ID        string `json:"kid"`
			Use       string `json:"use"`
			Algorithm string `json:"alg"`
			Modulus   string `json:"n"`
			Exponent  string `json:"e"`
		} `json:"keys"`
	}
	if err := send(ctx, http.MethodGet, issuer+"/.well-known/jwks.json", "", "", &set); err != nil {
		return nil, fmt.Errorf("read the public keys: %w", err)
	}
	for i := range set.Keys {
		key := &set.Keys[i]
		if key.ID != keyID || key.Type != "RSA" || key.Use != "" && key.Use != "sig" || key.Algorithm != "" && key.Algorithm != "RS256" {
			continue
		}
		modulus, err := base64.RawURLEncoding.DecodeString(key.Modulus)
		if err != nil {
			return nil, fmt.Errorf("read the public key: %w", err)
		}
		exponent, err := base64.RawURLEncoding.DecodeString(key.Exponent)
		if err != nil {
			return nil, fmt.Errorf("read the public key: %w", err)
		}
		public := &rsa.PublicKey{N: new(big.Int).SetBytes(modulus), E: int(new(big.Int).SetBytes(exponent).Int64())}
		if public.N.BitLen() < minKeyBits {
			return nil, fmt.Errorf("the public key has %d bits, want %d or more", public.N.BitLen(), minKeyBits)
		}
		return public, nil
	}
	return nil, errors.New("the issuer has no public key for the ID token")
}
