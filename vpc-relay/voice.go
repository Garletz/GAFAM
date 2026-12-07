package main

// voice.go — GAFAM Voice Relay (Twilio Voice SDK, browser WebRTC).
//
// P1 scope: outbound calls from the browser (gafam.cloud) with a verified
// caller ID. The VPC only:
//   - issues short-lived Twilio Access Tokens to authenticated web sessions,
//   - answers Twilio's TwiML webhook with a destination allowlist,
//   - records call metadata for the dashboard.
//
// No Asterisk, no SIP trunk, no RTP ports. Twilio carries the media.

import (
	"crypto/hmac"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// voiceConfig is loaded from the environment on every request so a restart is
// not required to change the allowlist or caller ID.
type voiceConfig struct {
	AccountSID       string
	APIKey           string
	APISecret        string
	TwiMLAppSID      string
	AuthToken        string
	CallerID         string
	DID              string
	Identity         string
	AllowedCountries []string
	MaxCallMinutes   int
	RateLimitPerHour int
	BlockEmergency   bool
	PublicURL        string
	StatusURL        string
	TokenTTL         time.Duration
}

func voiceEnvInt(key string, def int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func voiceEnvBool(key string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	if v == "" {
		return def
	}
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

func loadVoiceConfig() voiceConfig {
	cfg := voiceConfig{
		AccountSID:       strings.TrimSpace(os.Getenv("TWILIO_ACCOUNT_SID")),
		APIKey:           strings.TrimSpace(os.Getenv("TWILIO_API_KEY")),
		APISecret:        strings.TrimSpace(os.Getenv("TWILIO_API_SECRET")),
		TwiMLAppSID:      strings.TrimSpace(os.Getenv("TWILIO_TWIML_APP_SID")),
		AuthToken:        strings.TrimSpace(os.Getenv("TWILIO_AUTH_TOKEN")),
		CallerID:         strings.TrimSpace(os.Getenv("VOICE_CALLER_ID")),
		DID:              strings.TrimSpace(os.Getenv("VOICE_DID")),
		Identity:         strings.TrimSpace(os.Getenv("VOICE_IDENTITY")),
		PublicURL:        strings.TrimSpace(os.Getenv("VOICE_PUBLIC_URL")),
		StatusURL:        strings.TrimSpace(os.Getenv("VOICE_STATUS_URL")),
		MaxCallMinutes:   voiceEnvInt("VOICE_MAX_CALL_MINUTES", 30),
		RateLimitPerHour: voiceEnvInt("VOICE_RATE_LIMIT_PER_HOUR", 10),
		BlockEmergency:   voiceEnvBool("VOICE_BLOCK_EMERGENCY", true),
		TokenTTL:         time.Duration(voiceEnvInt("VOICE_TOKEN_TTL_SECONDS", 600)) * time.Second,
	}
	if cfg.Identity == "" {
		cfg.Identity = "gary"
	}
	if cfg.CallerID == "" {
		cfg.CallerID = cfg.DID
	}
	for _, c := range strings.Split(os.Getenv("VOICE_ALLOWED_COUNTRIES"), ",") {
		c = strings.ToUpper(strings.TrimSpace(c))
		if c != "" {
			cfg.AllowedCountries = append(cfg.AllowedCountries, c)
		}
	}
	if len(cfg.AllowedCountries) == 0 {
		cfg.AllowedCountries = []string{"FR", "US"}
	}
	return cfg
}

// initVoice creates the call log table. Safe to run on every boot.
func initVoice() {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS gafam_calls (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		call_sid TEXT UNIQUE,
		identity TEXT,
		to_number TEXT,
		caller_id TEXT,
		status TEXT DEFAULT 'initiated',
		direction TEXT DEFAULT 'outbound',
		duration_sec INTEGER DEFAULT 0,
		started_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);`)
	if err != nil {
		log.Fatal("Failed to create gafam_calls table:", err)
	}
	db.Exec(`CREATE INDEX IF NOT EXISTS idx_gafam_calls_identity_started ON gafam_calls(identity, started_at)`)
	log.Println("Voice tables initialized.")
}

// --- Helpers ---

func voiceSessionToken(r *http.Request) string {
	if t := r.URL.Query().Get("token"); t != "" {
		return t
	}
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	return ""
}

func normalizeE164(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "client:")
	var b strings.Builder
	for i, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '+' && i == 0:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func digitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

var emergencyShortCodes = map[string]bool{
	"112": true, "911": true, "999": true,
	"15": true, "17": true, "18": true, "196": true,
	"114": true, "119": true, "110": true, "111": true, "000": true,
}

// isEmergencyNumber blocks emergency short codes and any malformed short
// destination (e.g. +1911). Twilio Voice does not support emergency calls.
func isEmergencyNumber(s string) bool {
	d := digitsOnly(s)
	if emergencyShortCodes[d] {
		return true
	}
	if len(d) > 0 && len(d) <= 4 {
		return true
	}
	return false
}

type e164Prefix struct {
	prefix string
	iso    string
}

var e164Prefixes = []e164Prefix{
	{"1", "US"}, {"33", "FR"}, {"44", "GB"}, {"49", "DE"}, {"34", "ES"}, {"39", "IT"},
	{"41", "CH"}, {"32", "BE"}, {"31", "NL"}, {"351", "PT"}, {"212", "MA"}, {"213", "DZ"},
	{"216", "TN"}, {"221", "SN"}, {"225", "CI"}, {"237", "CM"}, {"243", "CD"}, {"352", "LU"},
	{"353", "IE"}, {"43", "AT"}, {"45", "DK"}, {"46", "SE"}, {"47", "NO"}, {"48", "PL"},
}

func init() {
	// Longest prefix first so +351 is not read as +35x.
	sort.SliceStable(e164Prefixes, func(i, j int) bool {
		return len(e164Prefixes[i].prefix) > len(e164Prefixes[j].prefix)
	})
}

func countryISO(e164 string) string {
	d := digitsOnly(e164)
	for _, p := range e164Prefixes {
		if strings.HasPrefix(d, p.prefix) {
			return p.iso
		}
	}
	return ""
}

var premiumPrefixes = []string{
	"+338",  // France: 08xx (toll-free and premium-rate)
	"+1900", // US premium
	"+1976", // US premium
}

// isAllowedNumber validates an E.164 destination against the country allowlist
// and always rejects emergency/short codes and known premium-rate prefixes.
func isAllowedNumber(s string, allowed []string) bool {
	if isEmergencyNumber(s) {
		return false
	}
	e := normalizeE164(s)
	if !strings.HasPrefix(e, "+") || len(digitsOnly(e)) < 8 {
		return false
	}
	for _, p := range premiumPrefixes {
		if strings.HasPrefix(e, p) {
			return false
		}
	}
	if len(allowed) == 0 {
		return true
	}
	iso := countryISO(e)
	if iso == "" {
		return false
	}
	for _, a := range allowed {
		if strings.EqualFold(a, iso) {
			return true
		}
	}
	return false
}

func voiceRateExceeded(identity string, limit int) bool {
	if limit <= 0 || identity == "" {
		return false
	}
	since := time.Now().UTC().Add(-time.Hour).Format("2006-01-02 15:04:05")
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM gafam_calls WHERE identity = ? AND started_at >= ?`, identity, since).Scan(&n); err != nil {
		return false
	}
	return n >= limit
}

func voiceRecordCall(callSID, identity, to, callerID, status string, duration int) {
	if callSID == "" {
		return
	}
	_, err := db.Exec(`INSERT INTO gafam_calls (call_sid, identity, to_number, caller_id, status, duration_sec)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(call_sid) DO UPDATE SET
			status = excluded.status,
			duration_sec = excluded.duration_sec,
			updated_at = CURRENT_TIMESTAMP`,
		callSID, identity, to, callerID, status, duration)
	if err != nil {
		log.Printf("voice: record call %s: %v", callSID, err)
	}
}

// validateTwilioSignature verifies X-Twilio-Signature (HMAC-SHA1 over the exact
// public URL followed by sorted POST params). If AuthToken is empty we are in
// dev mode and accept the request.
func validateTwilioSignature(authToken, publicURL string, r *http.Request) bool {
	if authToken == "" {
		return true
	}
	sig := r.Header.Get("X-Twilio-Signature")
	if sig == "" {
		return false
	}
	_ = r.ParseForm()

	u := publicURL
	if u == "" {
		scheme := "https"
		if p := r.Header.Get("X-Forwarded-Proto"); p != "" {
			scheme = p
		} else if r.TLS == nil {
			scheme = "http"
		}
		host := r.Host
		if h := r.Header.Get("X-Forwarded-Host"); h != "" {
			host = h
		}
		u = scheme + "://" + host + r.URL.RequestURI()
	}

	keys := make([]string, 0, len(r.PostForm))
	for k := range r.PostForm {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var sb strings.Builder
	sb.WriteString(u)
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteString(r.PostForm.Get(k))
	}

	mac := hmac.New(sha1.New, []byte(authToken))
	mac.Write([]byte(sb.String()))
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(expected), []byte(sig)) == 1
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func twimlDial(callerID, to string, maxMinutes int) string {
	return twimlDialAction(callerID, to, maxMinutes, "")
}

func twimlDialAction(callerID, to string, maxMinutes int, actionURL string) string {
	if maxMinutes <= 0 {
		maxMinutes = 30
	}
	action := ""
	if actionURL != "" {
		action = fmt.Sprintf(` action="%s" method="POST"`, xmlEscape(actionURL))
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Response>
  <Dial callerId="%s" timeLimit="%d"%s>
    <Number>%s</Number>
  </Dial>
</Response>`, xmlEscape(callerID), maxMinutes*60, action, xmlEscape(to))
}

func twimlReject() string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<Response>
  <Reject reason="rejected"/>
</Response>`
}

func writeTwiml(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, body)
}

// --- Handlers ---

// POST /api/web/voice/token — session protected.
func voiceTokenHandler(w http.ResponseWriter, r *http.Request) {
	cfg := loadVoiceConfig()
	if cfg.APIKey == "" || cfg.APISecret == "" || cfg.TwiMLAppSID == "" || cfg.CallerID == "" {
		sendJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "voice not configured (TWILIO_API_KEY / TWILIO_API_SECRET / TWILIO_TWIML_APP_SID / VOICE_CALLER_ID)",
		})
		return
	}

	identity := cfg.Identity
	if os.Getenv("VOICE_IDENTITY") == "" {
		if token := voiceSessionToken(r); token != "" {
			var phone string
			if err := db.QueryRow(`SELECT COALESCE(phone,'') FROM gafam_sessions WHERE session_token = ?`, token).Scan(&phone); err == nil && phone != "" {
				identity = phoneToSubdomain(phone)
			}
		}
	}

	if voiceRateExceeded(identity, cfg.RateLimitPerHour) {
		sendJSON(w, http.StatusTooManyRequests, map[string]string{"error": "voice rate limit reached"})
		return
	}

	tok, err := makeTwilioAccessToken(cfg, identity, cfg.TokenTTL)
	if err != nil {
		sendJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	sendJSON(w, http.StatusOK, map[string]interface{}{
		"token":             tok,
		"identity":          identity,
		"expires_in":        int(cfg.TokenTTL.Seconds()),
		"caller_id":         cfg.CallerID,
		"allowed_countries": cfg.AllowedCountries,
	})
}

// GET /api/web/voice/config — session protected, non-sensitive.
func voiceConfigHandler(w http.ResponseWriter, r *http.Request) {
	cfg := loadVoiceConfig()
	sendJSON(w, http.StatusOK, map[string]interface{}{
		"enabled":           cfg.APIKey != "" && cfg.APISecret != "" && cfg.TwiMLAppSID != "" && cfg.CallerID != "",
		"caller_id":         cfg.CallerID,
		"has_twilio_number": cfg.DID != "",
		"allowlist":         cfg.AllowedCountries,
		"max_call_minutes":  cfg.MaxCallMinutes,
		"emergency_blocked": cfg.BlockEmergency,
		"identity":          cfg.Identity,
	})
}

func voiceTestTwiml(cfg voiceConfig) string {
	msg := fmt.Sprintf(
		"Hello. This is a GAFAM Voice test call. Your caller ID is %s. "+
			"This call is routed through your GAFAM VPC relay and Twilio. "+
			"The number displayed on your phone is your verified number. "+
			"If you hear this message, the relay, the caller ID and the outbound line are working. Goodbye.",
		cfg.CallerID)
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Response>
  <Say voice="Polly.Joanna" language="en-US">%s</Say>
</Response>`, xmlEscape(msg))
}

func twilioCreateCall(cfg voiceConfig, to, from, twiml, statusURL string) (string, string, error) {
	if cfg.AccountSID == "" || cfg.AuthToken == "" {
		return "", "", fmt.Errorf("voice: missing TWILIO_ACCOUNT_SID / TWILIO_AUTH_TOKEN")
	}
	form := url.Values{}
	form.Set("To", to)
	form.Set("From", from)
	form.Set("Twiml", twiml)
	if statusURL != "" {
		form.Set("StatusCallback", statusURL)
		form.Set("StatusCallbackMethod", "POST")
	}
	req, err := http.NewRequest(http.MethodPost,
		"https://api.twilio.com/2010-04-01/Accounts/"+cfg.AccountSID+"/Calls.json",
		strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", err
	}
	req.SetBasicAuth(cfg.AccountSID, cfg.AuthToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	var out struct {
		SID     string `json:"sid"`
		Status  string `json:"status"`
		Message string `json:"message"`
		Code    int    `json:"code"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("twilio %d: %s", resp.StatusCode, out.Message)
	}
	return out.SID, out.Status, nil
}

// POST /api/web/voice/test-call — places a real test call server-side (no mic needed)
// and plays an English message describing the relay and caller ID.
func voiceTestCallHandler(w http.ResponseWriter, r *http.Request) {
	cfg := loadVoiceConfig()
	if cfg.AccountSID == "" || cfg.AuthToken == "" || cfg.CallerID == "" {
		sendJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "voice test not configured (TWILIO_ACCOUNT_SID / TWILIO_AUTH_TOKEN / VOICE_CALLER_ID)",
		})
		return
	}

	var req struct {
		To string `json:"to"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	to := strings.TrimSpace(req.To)
	if to == "" {
		to = cfg.CallerID
	}
	to = normalizeE164(to)
	if to == "" {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid destination"})
		return
	}
	if cfg.BlockEmergency && isEmergencyNumber(to) {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": "emergency numbers are blocked"})
		return
	}
	if !isAllowedNumber(to, cfg.AllowedCountries) {
		sendJSON(w, http.StatusBadRequest, map[string]string{"error": "destination not allowed"})
		return
	}

	identity := cfg.Identity
	if os.Getenv("VOICE_IDENTITY") == "" {
		if token := voiceSessionToken(r); token != "" {
			var phone string
			if err := db.QueryRow(`SELECT COALESCE(phone,'') FROM gafam_sessions WHERE session_token = ?`, token).Scan(&phone); err == nil && phone != "" {
				identity = phoneToSubdomain(phone)
			}
		}
	}
	if voiceRateExceeded(identity, cfg.RateLimitPerHour) {
		sendJSON(w, http.StatusTooManyRequests, map[string]string{"error": "voice rate limit reached"})
		return
	}

	callSID, status, err := twilioCreateCall(cfg, to, cfg.CallerID, voiceTestTwiml(cfg), cfg.StatusURL)
	if err != nil {
		log.Printf("voice: test call to %s failed: %v", to, err)
		sendJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	voiceRecordCall(callSID, identity, to, cfg.CallerID, status, 0)
	sendJSON(w, http.StatusOK, map[string]interface{}{
		"call_sid": callSID,
		"status":   status,
		"to":       to,
		"from":     cfg.CallerID,
		"message":  "test call queued",
	})
}

// GET /api/web/voice/calls — session protected.
func voiceCallsHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := db.Query(`SELECT id, call_sid, COALESCE(identity,''), COALESCE(to_number,''), COALESCE(caller_id,''),
		COALESCE(status,''), COALESCE(duration_sec,0), COALESCE(started_at,''), COALESCE(updated_at,'')
		FROM gafam_calls ORDER BY id DESC LIMIT 50`)
	if err != nil {
		sendJSON(w, http.StatusInternalServerError, map[string]string{"error": "database error"})
		return
	}
	defer rows.Close()

	out := []map[string]interface{}{}
	for rows.Next() {
		var id, duration int
		var callSID, identity, to, callerID, status, startedAt, updatedAt string
		if err := rows.Scan(&id, &callSID, &identity, &to, &callerID, &status, &duration, &startedAt, &updatedAt); err == nil {
			out = append(out, map[string]interface{}{
				"id":           id,
				"call_sid":     callSID,
				"identity":     identity,
				"to":           to,
				"caller_id":    callerID,
				"status":       status,
				"duration_sec": duration,
				"started_at":   startedAt,
				"updated_at":   updatedAt,
			})
		}
	}
	sendJSON(w, http.StatusOK, map[string]interface{}{"calls": out})
}

// GET /api/web/voice/calls/{id} — session protected.
func voiceCallStatusHandler(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var rowID, duration int
	var callSID, identity, to, callerID, status, startedAt, updatedAt string
	err := db.QueryRow(`SELECT id, call_sid, COALESCE(identity,''), COALESCE(to_number,''), COALESCE(caller_id,''),
		COALESCE(status,''), COALESCE(duration_sec,0), COALESCE(started_at,''), COALESCE(updated_at,'')
		FROM gafam_calls WHERE id = ? OR call_sid = ? LIMIT 1`, id, id).Scan(
		&rowID, &callSID, &identity, &to, &callerID, &status, &duration, &startedAt, &updatedAt)
	if err != nil {
		sendJSON(w, http.StatusNotFound, map[string]string{"error": "call not found"})
		return
	}
	sendJSON(w, http.StatusOK, map[string]interface{}{
		"id":           rowID,
		"call_sid":     callSID,
		"identity":     identity,
		"to":           to,
		"caller_id":    callerID,
		"status":       status,
		"duration_sec": duration,
		"started_at":   startedAt,
		"updated_at":   updatedAt,
	})
}

// POST /api/voice/twiml — public webhook called by Twilio.
func voiceTwimlHandler(w http.ResponseWriter, r *http.Request) {
	cfg := loadVoiceConfig()
	_ = r.ParseForm()

	if !validateTwilioSignature(cfg.AuthToken, cfg.PublicURL, r) {
		http.Error(w, "invalid Twilio signature", http.StatusForbidden)
		return
	}

	to := r.FormValue("To")
	from := r.FormValue("From")
	callSID := r.FormValue("CallSid")
	identity := strings.TrimPrefix(from, "client:")
	if identity == "" {
		identity = cfg.Identity
	}

	if to == "" {
		writeTwiml(w, twimlReject())
		return
	}
	if cfg.BlockEmergency && isEmergencyNumber(to) {
		log.Printf("voice: blocked emergency destination %q", to)
		writeTwiml(w, twimlReject())
		return
	}
	if !isAllowedNumber(to, cfg.AllowedCountries) {
		log.Printf("voice: blocked non-allowlisted destination %q", to)
		writeTwiml(w, twimlReject())
		return
	}
	if voiceRateExceeded(identity, cfg.RateLimitPerHour) {
		log.Printf("voice: rate limit for identity %q", identity)
		writeTwiml(w, twimlReject())
		return
	}

	dest := normalizeE164(to)
	voiceRecordCall(callSID, identity, dest, cfg.CallerID, "initiated", 0)
	writeTwiml(w, twimlDialAction(cfg.CallerID, dest, cfg.MaxCallMinutes, cfg.StatusURL))
}

// POST /api/voice/status — public Twilio status callback.
func voiceStatusCallbackHandler(w http.ResponseWriter, r *http.Request) {
	cfg := loadVoiceConfig()
	_ = r.ParseForm()

	if !validateTwilioSignature(cfg.AuthToken, cfg.StatusURL, r) {
		http.Error(w, "invalid Twilio signature", http.StatusForbidden)
		return
	}

	callSID := r.FormValue("CallSid")
	status := r.FormValue("CallStatus")
	if status == "" {
		status = r.FormValue("DialCallStatus")
	}
	duration, _ := strconv.Atoi(r.FormValue("CallDuration"))
	if duration == 0 {
		duration, _ = strconv.Atoi(r.FormValue("DialCallDuration"))
	}
	if callSID != "" && status != "" {
		voiceRecordCall(callSID, "", "", "", status, duration)
	}
	w.WriteHeader(http.StatusNoContent)
}
