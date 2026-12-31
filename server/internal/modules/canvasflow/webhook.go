package canvasflow

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const webhookToleranceSeconds = 300

var (
	webhookSigEntryRegex = regexp.MustCompile(`^v1=[0-9a-f]{16}:([0-9a-f]{64})$`)
	webhookChallengeRe   = regexp.MustCompile(`"challenge"\s*:\s*"(cf_challenge_[\w-]+)"`)
)

type WebhookEvent struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Version    int    `json:"version"`
	OccurredAt string `json:"occurredAt"`
	Data       struct {
		FormID     string `json:"formId"`
		ResponseID string `json:"responseId"`
	} `json:"data"`
}

// VerifyWebhookSignature validates CanvasFlow's HMAC-SHA256 signature and 300-second replay window
// against any active signing secret (supporting zero-downtime secret rotation).
func VerifyWebhookSignature(headers http.Header, rawBody []byte, secrets []string, now time.Time) bool {
	if len(secrets) == 0 {
		return false
	}
	tsStr := strings.TrimSpace(headers.Get("CanvasFlow-Timestamp"))
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return false
	}
	if math.Abs(float64(now.Unix()-ts)) > webhookToleranceSeconds {
		return false
	}

	sigHeader := headers.Get("CanvasFlow-Signature")
	if strings.TrimSpace(sigHeader) == "" {
		return false
	}
	entries := strings.Split(sigHeader, ",")
	signedPayload := tsStr + "." + string(rawBody)

	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write([]byte(signedPayload))
		expected := mac.Sum(nil)

		for _, entry := range entries {
			m := webhookSigEntryRegex.FindStringSubmatch(strings.TrimSpace(entry))
			if len(m) != 2 {
				continue
			}
			got, decErr := hex.DecodeString(m[1])
			if decErr == nil && hmac.Equal(got, expected) {
				return true
			}
		}
	}
	return false
}

// ExtractWebhookChallenge extracts CanvasFlow's one-time verification challenge token if present.
func ExtractWebhookChallenge(rawBody []byte) (string, bool) {
	m := webhookChallengeRe.FindSubmatch(rawBody)
	if len(m) == 2 {
		return string(m[1]), true
	}
	return "", false
}

// ParseWebhookEvent decodes a verified raw CanvasFlow webhook JSON body.
func ParseWebhookEvent(rawBody []byte) (*WebhookEvent, error) {
	var ev WebhookEvent
	if err := json.Unmarshal(rawBody, &ev); err != nil {
		return nil, err
	}
	return &ev, nil
}
