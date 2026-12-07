package main

// voice_token.go — Twilio Access Token generation (Voice SDK / WebRTC).
//
// The token is a JWT signed with the Twilio API Key Secret (HS256). It is
// generated server-side and handed to the authenticated browser session; the
// secret never reaches the client.
//
// Format (Twilio programmable voice):
//   header  {"typ":"JWT","alg":"HS256","cty":"twilio-fpa;v=1"}
//   payload {"jti","grants":{"identity","voice":{...}},"iat","exp"}

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"
)

func b64url(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

// makeTwilioAccessToken builds a signed Twilio Access Token for the Voice SDK.
func makeTwilioAccessToken(cfg voiceConfig, identity string, ttl time.Duration) (string, error) {
	if cfg.APIKey == "" || cfg.APISecret == "" || cfg.TwiMLAppSID == "" {
		return "", fmt.Errorf("voice: missing TWILIO_API_KEY / TWILIO_API_SECRET / TWILIO_TWIML_APP_SID")
	}
	if identity == "" {
		identity = "gafam"
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}

	now := time.Now().Unix()
	header := map[string]string{
		"typ": "JWT",
		"alg": "HS256",
		"cty": "twilio-fpa;v=1",
	}
	payload := map[string]interface{}{
		"jti": fmt.Sprintf("%s-%d", cfg.APIKey, now),
		"grants": map[string]interface{}{
			"identity": identity,
			"voice": map[string]interface{}{
				"outgoing": map[string]string{
					"application_sid": cfg.TwiMLAppSID,
				},
				"incoming": map[string]bool{
					"allow": false,
				},
			},
		},
		"iat": now,
		"exp": now + int64(ttl.Seconds()),
		"iss": cfg.APIKey,
		"sub": cfg.AccountSID,
	}

	h, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	p, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	signingInput := b64url(h) + "." + b64url(p)
	mac := hmac.New(sha256.New, []byte(cfg.APISecret))
	mac.Write([]byte(signingInput))
	sig := b64url(mac.Sum(nil))
	return signingInput + "." + sig, nil
}
