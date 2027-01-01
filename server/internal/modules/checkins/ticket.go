package checkins

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"time"
)

const (
	ticketPrefix     = "ct2"
	DefaultTicketTTL = 24 * time.Hour
	codeAlphabet     = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

// TicketPayload is the compact JSON payload signed inside each expiring HMAC QR ticket (`ct2.<payload>.<sig>`).
type TicketPayload struct {
	FestID    string `json:"f"`
	UserID    string `json:"u"`
	MemberID  string `json:"m"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
}

// TicketSigner issues and verifies expiring HMAC-SHA256 QR tickets (`ct2.<payload>.<sig>`).
type TicketSigner struct {
	key []byte
	ttl time.Duration
}

func NewTicketSigner(secret string) *TicketSigner {
	sum := sha256.Sum256([]byte("cadence-ticket-v2:" + secret))
	return &TicketSigner{key: sum[:], ttl: DefaultTicketTTL}
}

func (s *TicketSigner) Issue(festID, userID, memberID string) (string, error) {
	return s.IssueWithTTL(festID, userID, memberID, s.ttl, time.Now().UTC())
}

func (s *TicketSigner) IssueWithTTL(festID, userID, memberID string, ttl time.Duration, now time.Time) (string, error) {
	if ttl <= 0 {
		ttl = DefaultTicketTTL
	}
	iat := now.UTC().Unix()
	raw, err := json.Marshal(TicketPayload{
		FestID:    festID,
		UserID:    userID,
		MemberID:  memberID,
		IssuedAt:  iat,
		ExpiresAt: now.UTC().Add(ttl).Unix(),
	})
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	sig := s.sign(encoded)
	return ticketPrefix + "." + encoded + "." + sig, nil
}

func (s *TicketSigner) Verify(token string) (*TicketPayload, error) {
	return s.VerifyAt(token, time.Now().UTC())
}

func (s *TicketSigner) VerifyAt(token string, now time.Time) (*TicketPayload, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[0] != ticketPrefix {
		return nil, ErrInvalidTicket
	}
	encoded, gotSig := parts[1], parts[2]
	wantSig := s.sign(encoded)
	if !hmac.Equal([]byte(gotSig), []byte(wantSig)) {
		return nil, ErrInvalidTicket
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, ErrInvalidTicket
	}
	var payload TicketPayload
	if err := json.Unmarshal(raw, &payload); err != nil || payload.FestID == "" || payload.UserID == "" {
		return nil, ErrInvalidTicket
	}
	if payload.ExpiresAt <= 0 || now.UTC().Unix() > payload.ExpiresAt {
		return nil, ErrInvalidTicket
	}
	return &payload, nil
}

func (s *TicketSigner) sign(encoded string) string {
	mac := hmac.New(sha256.New, s.key)
	_, _ = mac.Write([]byte(encoded))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// GenerateStaticCode produces a random uppercase 6-char human-typeable gate code.
func GenerateStaticCode() (string, error) {
	buf := make([]byte, 6)
	for i := range buf {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(codeAlphabet))))
		if err != nil {
			return "", fmt.Errorf("generate static gate code: %w", err)
		}
		buf[i] = codeAlphabet[n.Int64()]
	}
	return string(buf), nil
}

// GenerateRotatingSecret produces a random 16-byte hex secret for TOTP-style rotating codes.
func GenerateRotatingSecret() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate rotating gate secret: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// CurrentRotatingCode derives a 6-character code for the given time bucket and its expiration time.
func CurrentRotatingCode(secret string, rotationSeconds int, now time.Time) (code string, expiresAt time.Time) {
	if rotationSeconds < 30 {
		rotationSeconds = 120
	}
	bucket := now.Unix() / int64(rotationSeconds)
	code = rotatingCodeForBucket(secret, bucket)
	expiresAt = time.Unix((bucket+1)*int64(rotationSeconds), 0).UTC()
	return code, expiresAt
}

// VerifyRotatingCode accepts the current time bucket and the immediately preceding bucket
// as a grace window so a user typing the code as it flips still succeeds.
func VerifyRotatingCode(secret string, rotationSeconds int, supplied string, now time.Time) bool {
	if secret == "" {
		return false
	}
	if rotationSeconds < 30 {
		rotationSeconds = 120
	}
	norm := strings.ToUpper(strings.TrimSpace(supplied))
	if norm == "" {
		return false
	}
	bucket := now.Unix() / int64(rotationSeconds)
	cur := rotatingCodeForBucket(secret, bucket)
	prev := rotatingCodeForBucket(secret, bucket-1)
	return hmac.Equal([]byte(norm), []byte(cur)) || hmac.Equal([]byte(norm), []byte(prev))
}

func rotatingCodeForBucket(secret string, bucket int64) string {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(bucket))
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(b[:])
	sum := mac.Sum(nil)

	out := make([]byte, 6)
	for i := 0; i < 6; i++ {
		out[i] = codeAlphabet[int(sum[i])%len(codeAlphabet)]
	}
	return fmt.Sprintf("%s", string(out))
}
