package main

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestMakeTwilioAccessToken(t *testing.T) {
	cfg := voiceConfig{AccountSID: "ACtest", APIKey: "SKtest", APISecret: "secret", TwiMLAppSID: "APtest"}
	tok, err := makeTwilioAccessToken(cfg, "gary", 10*time.Minute)
	if err != nil {
		t.Fatalf("makeTwilioAccessToken: %v", err)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT parts, got %d", len(parts))
	}

	hb, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode header: %v", err)
	}
	var header map[string]string
	if err := json.Unmarshal(hb, &header); err != nil {
		t.Fatalf("unmarshal header: %v", err)
	}
	if header["alg"] != "HS256" || header["cty"] != "twilio-fpa;v=1" {
		t.Fatalf("unexpected header: %+v", header)
	}

	pb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	var payload struct {
		JTI    string `json:"jti"`
		Iss    string `json:"iss"`
		Sub    string `json:"sub"`
		Grants struct {
			Identity string `json:"identity"`
			Voice    struct {
				Outgoing struct {
					ApplicationSID string `json:"application_sid"`
				} `json:"outgoing"`
				Incoming struct {
					Allow bool `json:"allow"`
				} `json:"incoming"`
			} `json:"voice"`
		} `json:"grants"`
		Iat int64 `json:"iat"`
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(pb, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload.Iss != "SKtest" || payload.Sub != "ACtest" {
		t.Fatalf("iss/sub = %q/%q, want SKtest/ACtest", payload.Iss, payload.Sub)
	}
	if payload.Grants.Identity != "gary" {
		t.Fatalf("identity = %q", payload.Grants.Identity)
	}
	if payload.Grants.Voice.Outgoing.ApplicationSID != "APtest" {
		t.Fatalf("applicationSid = %q", payload.Grants.Voice.Outgoing.ApplicationSID)
	}
	if payload.Grants.Voice.Incoming.Allow {
		t.Fatal("incoming should be disabled")
	}
	if !strings.HasPrefix(payload.JTI, "SKtest-") {
		t.Fatalf("jti = %q", payload.JTI)
	}
	if payload.Exp-payload.Iat != 600 {
		t.Fatalf("ttl = %d", payload.Exp-payload.Iat)
	}

	mac := hmac.New(sha256.New, []byte(cfg.APISecret))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if expected != parts[2] {
		t.Fatal("signature mismatch")
	}
}

func TestMakeTwilioAccessTokenMissingConfig(t *testing.T) {
	if _, err := makeTwilioAccessToken(voiceConfig{}, "gary", time.Minute); err == nil {
		t.Fatal("expected error for missing config")
	}
}

func TestNormalizeE164(t *testing.T) {
	cases := map[string]string{
		"+33 6 12 34 56 78": "+33612345678",
		"0033612345678":     "0033612345678",
		"client:gary":       "",
		"  +1 (415) 555-01": "+141555501",
	}
	for in, want := range cases {
		if got := normalizeE164(in); got != want {
			t.Errorf("normalizeE164(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsEmergencyNumber(t *testing.T) {
	for _, n := range []string{"112", "911", "15", "17", "18", "196", "114", "119", "+1911", "999"} {
		if !isEmergencyNumber(n) {
			t.Errorf("expected %q to be emergency/blocked", n)
		}
	}
	for _, n := range []string{"+33612345678", "+14155550100", "+33123456789"} {
		if isEmergencyNumber(n) {
			t.Errorf("expected %q to be allowed", n)
		}
	}
}

func TestIsAllowedNumber(t *testing.T) {
	allowed := []string{"FR", "US"}
	cases := []struct {
		num  string
		want bool
	}{
		{"+33612345678", true},
		{"+14155550100", true},
		{"+447700900123", false}, // GB not in allowlist
		{"+33123456789", true},
		{"12", false},           // too short
		{"+1911", false},        // emergency/malformed
		{"+33612", false},       // too short
		{"112", false},          // emergency
		{"+33899123456", false}, // FR premium (08xx)
		{"+19005551234", false}, // US premium
	}
	for _, c := range cases {
		if got := isAllowedNumber(c.num, allowed); got != c.want {
			t.Errorf("isAllowedNumber(%q) = %v, want %v", c.num, got, c.want)
		}
	}
}

func TestCountryISO(t *testing.T) {
	cases := map[string]string{
		"+33612345678":  "FR",
		"+14155550100":  "US",
		"+447700900123": "GB",
		"+351912345678": "PT",
		"+212612345678": "MA",
	}
	for num, want := range cases {
		if got := countryISO(num); got != want {
			t.Errorf("countryISO(%q) = %q, want %q", num, got, want)
		}
	}
}

func TestTwimlDial(t *testing.T) {
	out := twimlDial("+33612345678", "+14155550100", 30)
	for _, want := range []string{
		`callerId="+33612345678"`,
		`timeLimit="1800"`,
		`<Number>+14155550100</Number>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("twimlDial missing %q in %s", want, out)
		}
	}
}

func TestTwimlDialEscapes(t *testing.T) {
	out := twimlDial(`+33"<>&`, "+14155550100", 5)
	if strings.Contains(out, `callerId="+33"<>&"`) {
		t.Fatal("callerId was not XML-escaped")
	}
}

func TestTwimlDialAction(t *testing.T) {
	out := twimlDialAction("+33612345678", "+14155550100", 30, "https://gafam.cloud/api/voice/status")
	if !strings.Contains(out, `action="https://gafam.cloud/api/voice/status"`) {
		t.Fatalf("missing action URL in %s", out)
	}
	if !strings.Contains(out, `method="POST"`) {
		t.Fatalf("missing method in %s", out)
	}
}

func TestVoiceTestTwiml(t *testing.T) {
	out := voiceTestTwiml(voiceConfig{CallerID: "+33628782725"})
	for _, want := range []string{
		"GAFAM Voice test call",
		"+33628782725",
		`language="en-US"`,
		"verified number",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("voiceTestTwiml missing %q in %s", want, out)
		}
	}
}

func TestValidateTwilioSignature(t *testing.T) {
	authToken := "12345"
	publicURL := "https://gafam.cloud/api/voice/twiml"
	form := url.Values{
		"To":   {"+33612345678"},
		"From": {"client:gary"},
	}
	// Compute the expected signature over the sorted params.
	params := map[string]string{"To": "+33612345678", "From": "client:gary"}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	sb.WriteString(publicURL)
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteString(params[k])
	}
	mac := hmac.New(sha1.New, []byte(authToken))
	mac.Write([]byte(sb.String()))
	goodSig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	req := httptest.NewRequest("POST", "/api/voice/twiml", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Twilio-Signature", goodSig)
	if !validateTwilioSignature(authToken, publicURL, req) {
		t.Fatal("valid signature rejected")
	}

	req2 := httptest.NewRequest("POST", "/api/voice/twiml", strings.NewReader(form.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req2.Header.Set("X-Twilio-Signature", "not-a-signature")
	if validateTwilioSignature(authToken, publicURL, req2) {
		t.Fatal("invalid signature accepted")
	}
}

func TestValidateTwilioSignatureDevMode(t *testing.T) {
	req := httptest.NewRequest("POST", "/api/voice/twiml", nil)
	if !validateTwilioSignature("", "", req) {
		t.Fatal("empty auth token should be accepted in dev mode")
	}
}
