package transport

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var (
	ErrBadClipToken     = errors.New("clip token is not valid")
	ErrClipTokenExpired = errors.New("clip token has expired")
)

const (
	RealmLobby = "lobby"
	RealmDaily = "daily"
)

type ClipClaim struct {
	Realm    string
	ScopeID  string
	ItemID   string
	PlayerID string
	Expires  time.Time
}

type ClipSigner struct {
	secret []byte
	ttl    time.Duration
}

func NewClipSigner(secret string, ttl time.Duration) (*ClipSigner, error) {
	key := []byte(secret)
	if len(key) == 0 {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("generate clip secret: %w", err)
		}
	}
	return &ClipSigner{secret: key, ttl: ttl}, nil
}

func (s *ClipSigner) Mint(realm, scopeID, itemID, playerID string) string {
	body := strings.Join([]string{realm, scopeID, itemID, playerID, strconv.FormatInt(time.Now().Add(s.ttl).Unix(), 10)}, "|")
	encoded := base64.RawURLEncoding.EncodeToString([]byte(body))
	return encoded + "." + s.sign(encoded)
}

func (s *ClipSigner) Verify(token string) (ClipClaim, error) {
	encoded, signature, found := strings.Cut(token, ".")
	if !found || !hmac.Equal([]byte(signature), []byte(s.sign(encoded))) {
		return ClipClaim{}, ErrBadClipToken
	}
	body, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return ClipClaim{}, ErrBadClipToken
	}
	parts := strings.Split(string(body), "|")
	if len(parts) != 5 {
		return ClipClaim{}, ErrBadClipToken
	}
	seconds, err := strconv.ParseInt(parts[4], 10, 64)
	if err != nil {
		return ClipClaim{}, ErrBadClipToken
	}
	expires := time.Unix(seconds, 0)
	if time.Now().After(expires) {
		return ClipClaim{}, ErrClipTokenExpired
	}
	return ClipClaim{Realm: parts[0], ScopeID: parts[1], ItemID: parts[2], PlayerID: parts[3], Expires: expires}, nil
}

func (s *ClipSigner) sign(encoded string) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(encoded))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
