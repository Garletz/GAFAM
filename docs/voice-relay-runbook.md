# Voice Relay — Runbook (P0)

> Twilio Voice SDK in the browser (`gafam.cloud`), no Asterisk in P0.
> See `docs/voice-relay-plan.md` for the architecture and use cases.

---

## 0. Deployment status (2026-12-02)

| Piece | State |
|---|---|
| VPC `46.101.144.151` | `/root/.env.voice` installed, `gafam-api` recreated with `--env-file` |
| Worker secret | `VOICE_VPC_URL=http://46.101.144.151:5150` |
| TwiML App | `AP5523a598014082d85a12aea6a56c6136` → `https://gafam.cloud/api/voice/twiml` (POST) |
| API Key | Restricted key `SKe32690...` (stored server-side only) |
| HTTP pipeline test | ✅ nominal → `<Dial callerId="+33628782725">`; 112 / UK / FR premium → `<Reject>` |
| Token endpoint test | ✅ `identity=gary`, `caller_id=+33628782725`, app SID, TTL 600 |
| **Remaining blocker** | Twilio account is **Trial**: verification of `+33628782725` and number purchase are refused until the account is upgraded (`Add starting balance` + card). A real PSTN call cannot be tested before that. |

> After the upgrade, add the Caller ID again (SMS verification) and the first real call will work.

---

## 1. What is already in the repo

| File | Role |
|---|---|
| `vpc-relay/voice.go` | Token/config/calls handlers, allowlist, TwiML, signature check, SQLite call log |
| `vpc-relay/voice_token.go` | Twilio Access Token (JWT HS256) generation |
| `vpc-relay/voice_test.go` | Token, allowlist, emergency, TwiML, signature tests |
| `frontend/src/routes/api/voice/[action]/+server.ts` | Worker proxy: session actions → VPC, Twilio webhooks → VPC |
| `frontend/src/lib/VoiceDialer.svelte` | Browser dialer (`@twilio/voice-sdk`) |
| `frontend/src/routes/[phone]/+page.svelte` | New **Voice** tab in Organic Tools |
| `.env.voice.example` | Environment template (no secrets) |
| `deploy-vpc.sh` | Loads `/root/.env.voice` automatically if present |

---

## 2. Twilio console (one-time)

1. **Enable 2FA** on the account.
2. **Verify your real number** → *Verified Caller ID* (call or SMS). Do this while you still have the phone.
   - This is the number the callee will see. No Twilio number is required for P0.
3. Create a **TwiML App**:
   - **Voice URL**: `https://gafam.cloud/api/voice/twiml`
   - **Method**: `POST`
   - Copy the **Application SID** (`AP...`).
4. Create an **API Key** (restricted) and copy the **Key SID** (`SK...`) + **Secret**.
5. **Voice Geographic Permissions**: allow **France** (and US if needed).
6. **Spending cap + alerts**.
7. (Trial only) verify the destination numbers you will call.

> The `Auth Token` is only used to validate `X-Twilio-Signature`. Keep it server-side.

---

## 3. VPC environment

Create `/root/.env.voice` on the VPS from `.env.voice.example`:

```env
TWILIO_ACCOUNT_SID=AC...
TWILIO_API_KEY=SK...
TWILIO_API_SECRET=...
TWILIO_TWIML_APP_SID=AP...
TWILIO_AUTH_TOKEN=...

VOICE_CALLER_ID=+33...          # your verified number
VOICE_IDENTITY=gary
VOICE_ALLOWED_COUNTRIES=FR,US
VOICE_MAX_CALL_MINUTES=30
VOICE_RATE_LIMIT_PER_HOUR=10
VOICE_TOKEN_TTL_SECONDS=600
VOICE_BLOCK_EMERGENCY=true

VOICE_PUBLIC_URL=https://gafam.cloud/api/voice/twiml
VOICE_STATUS_URL=https://gafam.cloud/api/voice/status
```

`deploy-vpc.sh` adds `--env-file /root/.env.voice` to `gafam-api` if the file exists. If the container is already running, restart it:

```bash
docker rm -f gafam-api
# re-run deploy-vpc.sh, or:
docker run -d --name gafam-api ... --env-file /root/.env.voice ghcr.io/garletz/gafam:latest
```

---

## 4. Cloudflare Worker

The Worker needs the VPC base URL (no session token) for the Twilio webhooks:

```bash
cd frontend
npx wrangler secret put VOICE_VPC_URL
# e.g. http://203.0.113.10:5150
```

Build + deploy:

```bash
npm run build
npx wrangler deploy
```

The public webhook URLs are then:

- `https://gafam.cloud/api/voice/twiml`
- `https://gafam.cloud/api/voice/status`

---

## 5. Test

### 5.1 Backend unit tests

```bash
cd vpc-relay
go test ./...
```

### 5.2 Token endpoint (needs a valid web session token)

```bash
curl -s -X POST "https://gafam.cloud/api/voice/token?vpcUrl=http://VPC_IP:5150&token=SESSION_TOKEN"
```

Expected: `{ "token": "eyJ...", "identity": "gary", "caller_id": "+33...", ... }`.

### 5.3 TwiML webhook (dev, no signature validation if `TWILIO_AUTH_TOKEN` is empty)

```bash
curl -s -X POST "http://VPC_IP:5150/api/voice/twiml" \
  -d "To=+33612345678" -d "From=client:gary" -d "CallSid=CA_test"
```

Expected: `<Dial callerId="+33..." ...><Number>+33612345678</Number></Dial>`.

### 5.4 Browser

1. Open `https://gafam.cloud/<phone>`.
2. Organic Tools → **Voice**.
3. The badge should show **Prêt** and the CLI should be your verified number.
4. Enter a destination and click **Appeler**.
5. Accept the microphone permission.
6. The callee should see your verified number.

### 5.5 Test call (no microphone needed)

`POST /api/web/voice/test-call` (session protected) with `{"to":"+33..."}` (defaults to
`VOICE_CALLER_ID`) places a server-side Twilio call that plays an English test message
describing the relay and the caller ID. The **Test call** button in the Voice tab uses it.
Useful on machines without a microphone (e.g. Mac mini): the call goes to your phone, not
through the browser. The Twilio status callback updates `gafam_calls`.

```bash
curl -X POST "http://VPC_IP:5150/api/web/voice/test-call" \
  -H "Authorization: Bearer SESSION_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"to":"+33612345678"}'
```

---

## 6. Troubleshooting

| Symptom | Likely cause | Fix |
|---|---|---|
| `Voice non configuré` | Missing `TWILIO_*` / `VOICE_CALLER_ID` | Fill `/root/.env.voice`, restart `gafam-api` |
| `Token refusé` 503 | API Key / TwiML App SID missing | Check Twilio console + env |
| 403 on TwiML | Signature mismatch | `VOICE_PUBLIC_URL` must exactly match the TwiML App URL; `TWILIO_AUTH_TOKEN` must be the Auth Token |
| `Reject` TwiML | Destination blocked | Check `VOICE_ALLOWED_COUNTRIES`, emergency/short code, rate limit |
| Call fails with 13224 / geo | Geo permissions | Enable France in Twilio Voice Geographic Permissions |
| No audio | Browser mic / network | Check Chrome permissions, HTTPS, try another network |
| Callee sees "unknown" | Verified Caller ID not verified | Verify the number in Twilio |
| `VOICE_VPC_URL` missing | Worker secret not set | `npx wrangler secret put VOICE_VPC_URL` |
| TwiML `31100 Missing application SID` | VoiceGrant uses `applicationSid` | Use `application_sid` (snake_case) in the token |
| `31202 JWT signature validation failed` | Wrong / 0-permission Restricted API key | Use a Standard or Main API key for token signing |
| `NotFoundError: Requested device not found` | Browser has no microphone | Use a browser with mic access (regular Chrome), grant permission |

---

## 7. Security checklist

- [ ] `TWILIO_AUTH_TOKEN` and `TWILIO_API_SECRET` only in `/root/.env.voice` / Wrangler secrets.
- [ ] `VOICE_PUBLIC_URL` matches the TwiML App URL exactly.
- [ ] Allowlist limited to `FR,US` (or fewer).
- [ ] Emergency numbers blocked (`VOICE_BLOCK_EMERGENCY=true`).
- [ ] Rate limit + call duration cap enabled.
- [ ] Twilio spending cap + alerts.
- [ ] 2FA on Twilio and Cloudflare.
- [ ] Rotate the API Key if it leaks.
- [ ] Never use this service for 112/911.

---

## 7.1 CSRF note

SvelteKit's built-in origin check is disabled (`csrf.checkOrigin: false` in
`frontend/svelte.config.js`) because Twilio posts cross-origin form-encoded
webhooks to `/api/voice/*`. The app authenticates with Bearer tokens (not
cookies), so this does not open a cookie-based CSRF vector. Every Twilio
webhook is still authenticated by `X-Twilio-Signature` on the VPC.

---

## 8. What is not implemented yet (P1/P2)

- Inbound calls (needs a Twilio number + `incoming.allow=true`).
- SMS attestation from the real number (optional redundancy).
- Asterisk / GSM gateway fallback (P3).
- Per-call status upsert from the browser SDK (the TwiML `<Dial action>` callback is wired; verify in Twilio logs).
- UI history filtering / pagination.
