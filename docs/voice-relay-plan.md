# GAFAM Voice Relay — Plan d'implémentation (v2)

> **Statut :** PLAN v2 — décisions validées, à implémenter.
> **Date :** 2026-12-02
> **Périmètre P1 :** appels **sortants** depuis le navigateur (`gafam.cloud`, Chrome mobile + desktop), via **Twilio Voice SDK**, avec **Verified Caller ID = vrai numéro**.
> **Hors périmètre P1 :** appels entrants, Asterisk, passerelle GSM, clonage SIM, spoof d'un numéro tiers, appels d'urgence 112/911.
> **Principe :** le navigateur est le softphone ; Twilio fait le WebRTC et la terminaison PSTN ; le VPC ne fait que délivrer un **Access Token** court et un **TwiML** contrôlé.
>
> **Statut P0 : ✅ implémenté.** `vpc-relay/voice.go`, `vpc-relay/voice_token.go`, `vpc-relay/voice_test.go`, `frontend/src/lib/VoiceDialer.svelte`, `frontend/src/routes/api/voice/[action]/+server.ts`, `.env.voice.example`, `deploy-vpc.sh` (env-file), `docs/voice-relay-runbook.md`.

---

## 0. Décisions validées (2026-12-02)

| Question | Réponse | Conséquence |
|---|---|---|
| Pays du numéro | **US local** | ~1,15 $/mois, KYC simple, test rapide |
| Entrant | **Sortant seulement d'abord** | Pas de DID entrant en P1 ; entrant en P2 |
| Terminal | **Navigateur Chrome (mobile + desktop) dans `gafam.cloud`** | **Twilio Voice SDK**, pas de Linphone, pas d'Asterisk en P1 |
| Budget | **Minimum** ; appels rares, secours « téléphone perdu » | Pay-as-you-go, pas d'infra lourde |
| Mode B GSM | **Plus tard (P3)** | On garde Asterisk/GSM comme option de souveraineté |

**Conséquence majeure :** l'architecture Asterisk + SIP trunk de la v1 est **reportée en P3**. En P1, on utilise **Twilio Voice SDK** (WebRTC) : zéro serveur VoIP à maintenir, zéro port RTP à ouvrir, zéro TURN à gérer.

---

## 1. Résumé exécutif

Le besoin réel : **quand tu perds ton téléphone**, tu ouvres `gafam.cloud` dans Chrome et tu peux appeler un numéro depuis ton navigateur, en **affichant ton vrai numéro** (Verified Caller ID) pour que le destinataire te reconnaisse.

- Le **navigateur** porte l'audio (WebRTC via Twilio).
- `vpc-relay` délivre un **Access Token Twilio** à une session authentifiée.
- Twilio appelle un **TwiML** contrôlé par nous, qui ne compose que vers une **allowlist**.
- Le **vrai numéro** est vérifié une fois dans Twilio (Verified Caller ID) : il sert de CLI. **Aucun spoof** : c'est ton numéro, vérifié.
- **Pas d'Asterisk** en P1. On l'ajoutera en P3 si tu veux l'entrant, le GSM, ou la souveraineté.

> ⚠️ **Urgences 112/911 :** Twilio Voice **ne supporte pas** les appels d'urgence. Ce système ne doit **jamais** être utilisé pour le 112/911. En cas d'urgence réelle, utilise un autre téléphone (voisin, fixe, cabine). Le plan bloque ces préfixes.

---

## 2. Objectifs

| # | Objectif | Mesure de succès |
|---|---|---|
| O1 | Appeler depuis Chrome (mobile + desktop) sur `gafam.cloud` | Appel abouti, audio 2 sens |
| O2 | Afficher le **vrai numéro** au destinataire | CLI = numéro vérifié |
| O3 | Coût minimal | < 5 $/mois en usage rare |
| O4 | Aucun secret Twilio côté navigateur | Token court, API Key serveur |
| O5 | Empêcher l'abus (toll fraud) | Allowlist + rate limit + plafond |

---

## 3. Architecture retenue (P1)

```
┌──────────────────────────────┐
│  Chrome (mobile / desktop)   │
│  gafam.cloud                 │
│  @twilio/voice-sdk           │
│  - micro WebRTC              │
│  - device.connect({To})      │
└──────────────┬───────────────┘
               │ 1. GET /api/web/voice/token (session auth)
               │ 2. WSS WebRTC vers Twilio
               ▼
┌──────────────────────────────┐        ┌─────────────────────────────┐
│  vpc-relay (Go)              │        │  Twilio                     │
│  - voice_token.go            │───────►│  - Voice SDK (WebRTC)       │
│  - Access Token (TTL 1h)     │        │  - TwiML App                │
│  - /api/web/voice/twiml      │◄───────│  - Verified Caller ID       │
│  - allowlist + rate limit    │        │  - PSTN termination         │
│  - gafam_calls (SQLite)      │        └──────────────┬──────────────┘
└──────────────────────────────┘                       │
                                                       ▼
                                              ┌─────────────────┐
                                              │  Mobile / fixe  │
                                              │  du destinataire│
                                              └─────────────────┘
```

**Ce qui n'est plus nécessaire en P1 :** Asterisk, SIP trunk, ports RTP, TURN, certificats SIP, `fail2ban` SIP. Tout le média passe par l'edge WebRTC de Twilio.

---

## 4. Option souveraine (P3) — Asterisk + WebRTC

On garde l'architecture de la v1 en annexe (§16) pour plus tard :
- Asterisk + `chan_pjsip` + WSS + DTLS-SRTP + TURN (coturn) + JsSIP/SIP.js.
- Twilio Elastic SIP Trunk (ou OVH).
- Avantages : entrant, IVR, voicemail, passerelle GSM (mode B), indépendance Twilio.
- Coût : plus de setup, plus de surface d'attaque, plus de RAM.

**Décision :** ne pas le faire maintenant. Le besoin « téléphone perdu, appel rare » est couvert par le Voice SDK.

---

## 5. Composants & fichiers (P1)

| Composant | Fichier | Rôle | Phase |
|---|---|---|---|
| Plan | `docs/voice-relay-plan.md` | Ce document | ✅ |
| Token Twilio | `vpc-relay/voice_token.go` | Génère l'Access Token (JWT) | P0 |
| Handlers | `vpc-relay/voice.go` | `/token`, `/twiml`, `/config`, `/calls` | P0 |
| DB | `vpc-relay/main.go` (migration) | Table `gafam_calls` | P0 |
| Tests | `vpc-relay/voice_test.go` | Token, allowlist, signature | P0 |
| Frontend | `frontend/src/lib/VoiceDialer.svelte` | Bouton + composeur + statut | P0 |
| SDK | `frontend/package.json` | `@twilio/voice-sdk` | P0 |
| TwiML route | `frontend/src/routes/api/voice/twiml/+server.ts` **ou** `vpc-relay` | Réponse TwiML | P0 |
| Env | `.env.voice.example` | Variables sans secrets | P0 |
| Runbook | `docs/voice-relay-runbook.md` | Setup Twilio + dépannage | P1 |

---

## 6. Contrats d'API

### 6.1 `POST /api/web/voice/token`

Session authentifiée requise (`sessionMiddleware`).

```json
{ "identity": "gary" }
```

Réponse :

```json
{
  "token": "eyJ...",
  "identity": "gary",
  "expires_in": 3600,
  "caller_id": "+33612345678",
  "allowlist_country": ["FR", "US"]
}
```

Le token est un JWT Twilio signé avec l'**API Key Secret** (jamais envoyé au client). Grant :

```json
{
  "grants": {
    "voice": {
      "outgoing": { "applicationSid": "APxxxxxxxx" },
      "incoming": { "allow": false }
    }
  },
  "identity": "gary",
  "ttl": 3600
}
```

### 6.2 `POST /api/web/voice/twiml` (webhook Twilio)

Appelé par Twilio quand le navigateur compose. Doit :
1. Vérifier la **signature Twilio** (`X-Twilio-Signature`) avec l'Auth Token.
2. Vérifier que `To` est dans l'**allowlist** (préfixes pays / numéros autorisés).
3. Vérifier le **rate limit** (appels/min, appels/jour).
4. Retourner un TwiML `<Dial callerId="...">`.

Réponse valide :

```xml
<?xml version="1.0" encoding="UTF-8"?>
<Response>
  <Dial callerId="+33612345678" timeLimit="1800">
    <Number>+33698765432</Number>
  </Dial>
</Response>
```

Réponse refusée :

```xml
<?xml version="1.0" encoding="UTF-8"?>
<Response>
  <Reject reason="rejected"/>
</Response>
```

### 6.3 `GET /api/web/voice/config`

```json
{
  "enabled": true,
  "caller_id": "+33612345678",
  "has_twilio_number": false,
  "allowlist": ["FR", "US"],
  "max_call_minutes": 30,
  "emergency_blocked": true
}
```

### 6.4 `GET /api/web/voice/calls`

Historique (50 derniers), filtrable. Champs : `id`, `to`, `caller_id`, `status`, `started_at`, `duration_sec`, `twilio_call_sid`.

### 6.5 Sécurité des routes

- Token : `sessionMiddleware`, TTL court, `identity` fixe.
- TwiML : signature Twilio + allowlist + rate limit.
- Aucune route ne renvoie l'API Secret.

---

## 7. Flux détaillés

### 7.1 Sortant navigateur — nominal

1. L'utilisateur ouvre `gafam.cloud`, onglet « Appels ».
2. Le frontend appelle `POST /api/web/voice/token`.
3. `vpc-relay` vérifie la session, génère le token, le renvoie.
4. Le frontend initialise `new Device(token)` et `device.register()`.
5. L'utilisateur saisit un numéro, clique « Appeler ».
6. `device.connect({ params: { To: "+336..." } })`.
7. Twilio appelle le **TwiML App** → `POST /api/web/voice/twiml` avec `To`, `From`.
8. Le handler valide signature + allowlist + rate limit, renvoie `<Dial callerId="vrai numéro">`.
9. Twilio termine vers le PSTN ; l'audio passe navigateur ↔ Twilio ↔ destinataire.
10. Fin d'appel → mise à jour `gafam_calls` (via status callback Twilio).

### 7.2 « Téléphone perdu » — mode secours

- Le téléphone relais est offline → **pas de SMS d'attestation possible**.
- On s'appuie sur **Verified Caller ID** : le destinataire voit ton **vrai numéro**, même si l'appel part du navigateur.
- C'est exactement le scénario « je perds mon téléphone et je dois appeler ».
- **À faire avant de perdre le téléphone :** vérifier ton numéro dans Twilio (Verified Caller ID) pendant que tu l'as encore.

### 7.3 Attestation SMS (option, téléphone présent)

- Si le téléphone est en ligne, on peut **en plus** envoyer le SMS depuis le vrai numéro via l'outbox existant :
  `📞 Je t'appelle depuis le web, code 4821 — c'est bien moi.`
- Ce n'est plus le cœur du système : c'est une **redondance** pour les cas où le CLI vérifié serait mal attesté (STIR/SHAKEN B/C) ou filtré.
- Réutilise `queueSmsReply` / `INSERT INTO gafam_outbox`.

### 7.4 Entrant (P2)

- Non inclus en P1.
- En P2 : Voice Grant `incoming.allow=true`, `device.on('incoming')`, ou TwiML `<Dial><Client>gary</Client></Dial>`.
- Nécessite un numéro Twilio (DID).

### 7.5 Failover

| Panne | Action |
|---|---|
| Twilio Voice SDK indisponible | Message clair + bouton « réessayer » ; en P3, bascule Asterisk/GSM |
| Téléphone perdu | Mode 7.2 (Verified Caller ID), pas de SMS |
| Crédit Twilio épuisé | Alerte + plafond ; en P3, bascule GSM |
| Navigateur sans micro | Message + test micro |

### 7.6 Urgences

- **Bloquer** `112`, `911`, `999`, `15`, `17`, `18`, `196`, etc. dans l'allowlist.
- Afficher un avertissement dans l'UI : « Ne pas utiliser pour les urgences ».
- Twilio ne supporte pas le 911 ; ne pas compter dessus.

---

## 8. Cas d'usage

| ID | Scénario | Attendu | Anticipation |
|---|---|---|---|
| **UC-01** | Appel sortant navigateur (Chrome desktop) | Appel abouti, audio 2 sens | Test micro + codecs |
| **UC-02** | Appel sortant navigateur (Chrome mobile) | Idem | Même SDK, responsive |
| **UC-03** | Téléphone perdu → appel secours | CLIs = vrai numéro vérifié | Verified Caller ID fait à l'avance |
| **UC-04** | Destinataire ne reconnaît pas le DID | Voit le vrai numéro (mode 7.2) | Vérifier le numéro dans Twilio |
| **UC-05** | Appel vers un pays non autorisé | Refusé proprement | Allowlist pays |
| **UC-06** | Appel vers un numéro surtaxé | Refusé | Allowlist + regex |
| **UC-07** | Numéro d'urgence (112/911) | Bloqué + avertissement | Regex + UI |
| **UC-08** | Dépassement rate limit | Refusé + message | Compteur SQLite |
| **UC-09** | Token expiré | Refresh silencieux | `device.updateToken()` |
| **UC-10** | Micro refusé | Message + lien paramètres | `getUserMedia` error |
| **UC-11** | Pas de réseau / 4G faible | Message + retry | `device.on('error')` |
| **UC-12** | Twilio trial | Appels limités aux numéros vérifiés | Passer en payant |
| **UC-13** | Crédit épuisé | Alerte + blocage | Plafond + alerte |
| **UC-14** | Attestation STIR/SHAKEN B/C | Risque de spam labeling | SMS d'attestation en option |
| **UC-15** | Client veut le numéro Twilio (A) | CLI = DID | Acheter un numéro US |
| **UC-16** | Entrant (P2) | Navigateur sonne | Voice Grant incoming |
| **UC-17** | Multi-onglets | Un seul device actif | Détection / message |
| **UC-18** | Journal d'appels | Historique consultable | `gafam_calls` |
| **UC-19** | Abus du TwiML | Aucun appel non autorisé | Signature + allowlist |
| **UC-20** | Test end-to-end | Tous les tests §14 passent | Checklist |

---

## 9. Anticipations & risques

| Risque | Probabilité | Impact | Mitigation |
|---|---|---|---|
| **911/112 non supporté** | Certaine | Critique (sécurité) | Bloquer + avertir + « utilisez un autre téléphone » |
| **Verified Caller ID mal attesté** (B/C) | Moyenne | Moyen | SMS d'attestation en option ; tester avant |
| Numéro FR affiché comme international | Moyenne | Moyen | Tester ; sinon DID FR en P2 |
| Twilio trial limité | Élevée au début | Faible | Passer en payant après test |
| Fuite de token | Faible | Élevé | TTL 1h, HTTPS, pas de log |
| Fuite d'API Secret | Faible | Critique | `.env` ignoré, clé restreinte, 2FA |
| Abus TwiML (toll fraud) | Moyenne | Critique | Signature Twilio + allowlist + plafond |
| Micro/navigateur incompatible | Faible | Moyen | Chrome récent, HTTPS, permissions |
| Qualité audio réseau | Moyenne | Faible | Twilio edge, codec Opus |
| Coût imprévu | Faible | Moyen | Plafond + alertes |
| Dépendance Twilio | Moyenne | Moyen | P3 Asterisk/GSM en secours |
| Perte du téléphone avant vérification CLI | Moyenne | Élevé | **Vérifier le numéro maintenant** |

---

## 10. Checklist Twilio (ce que tu fais dans la console)

> ⚠️ **Ne colle jamais** l'`Auth Token` maître dans le chat. On utilisera une **clé API restreinte**. Les secrets iront dans `.env.voice` (non commité).

1. **2FA** sur le compte.
2. **(Optionnel) Acheter un numéro US local** (~1,15 $/mois).
   - Pour le budget minimum, on peut démarrer **sans numéro** et utiliser uniquement **Verified Caller ID**.
3. **Vérifier ton vrai numéro** dans Twilio → **Verified Caller ID** (appel ou SMS de vérification). **Fais-le tant que tu as encore le téléphone.**
4. **Créer un TwiML App** :
   - Voice URL = `https://<vpc>/api/web/voice/twiml` (ou route Cloudflare Worker) ;
   - noter le `Application SID` (`AP...`).
5. **Créer une clé API** (restreinte) + secret. Noter `API Key SID` (`SK...`) et le secret.
6. **Voice Geographic Permissions** : autoriser la France (et les pays voulus).
7. **Plafond de dépense + alertes**.
8. **(Trial)** vérifier les numéros de test.
9. **Me fournir via `.env`** : `Account SID`, `API Key SID`, `API Key Secret`, `TwiML App SID`, `callerId` vérifié, `DID` si acheté.

---

## 11. Sécurité

- **Token** : JWT signé serveur, TTL 1 h, `identity` fixe, grant `outgoing` uniquement.
- **TwiML** : valider `X-Twilio-Signature` (Auth Token), allowlist, rate limit, `timeLimit`.
- **Allowlist** : pays autorisés + regex de numéros ; bloquer surtaxés et urgences.
- **Secrets** : `.env.voice` ignoré ; clé API restreinte ; rotation ; 2FA.
- **Frontend** : jamais de secret ; HTTPS obligatoire (micro) ; CSP.
- **Plafond** Twilio + rate limit côté serveur.
- **Logs** : pas de token ni de secret ; journaliser `call_sid`, `to`, `status`.

---

## 12. Légal & conformité

- **Verified Caller ID** = ton numéro, vérifié : légal. Ce n'est pas du spoof.
- **Aucun** numéro tiers, **aucun** clonage SIM.
- **Urgences** : ne pas utiliser ; Twilio ne supporte pas le 911/112.
- **Enregistrement** : non inclus en P1 ; si ajouté, consentement + RGPD.
- **KYC** Twilio : obligatoire, non contournable.
- **ARCEP / STIR/SHAKEN** : on n'usurpe rien ; on teste l'affichage du numéro vérifié.

---

## 13. Coûts (usage rare)

| Poste | Coût indicatif |
|---|---|
| Numéro US (optionnel) | ~1,15 $/mois |
| Verified Caller ID seul | 0 $/mois |
| Voice SDK (WebRTC) | ~0,004 $/min |
| Terminaison US | ~0,014 $/min |
| Terminaison FR mobile | ~0,02–0,05 $/min (à vérifier) |
| **Total usage rare** | **< 5 $/mois** |

---

## 14. Phases

| Phase | Contenu | Critère de sortie |
|---|---|---|
| **P0 — Socle** | Twilio (clé API, TwiML App, Verified Caller ID), `voice_token.go`, `/token`, `/twiml`, dialer minimal | Appel navigateur → mobile abouti |
| **P1 — Durcissement** | Allowlist, rate limit, historique `gafam_calls`, erreurs UI, refresh token | Tests §15 verts |
| **P2 — Entrant** | Voice Grant incoming, DID, sonnerie navigateur | Appel entrant OK |
| **P3 — Souverain** | Asterisk + WebRTC + GSM (mode B), failover | Bascule testée |
| **P4 — Observabilité** | Métriques, alertes, runbook | Dashboard + alertes |

---

## 15. Tests & critères d'acceptation

- [ ] **T1** : `POST /api/web/voice/token` renvoie un JWT valide (session requise).
- [ ] **T2** : Le navigateur s'enregistre auprès de Twilio.
- [ ] **T3** : Appel vers un numéro autorisé aboutit (audio 2 sens).
- [ ] **T4** : Le destinataire voit le **vrai numéro** (Verified Caller ID).
- [ ] **T5** : Appel vers un pays/numéro non autorisé → `Reject`.
- [ ] **T6** : Rate limit déclenché après N appels.
- [ ] **T7** : Token expiré → refresh OK.
- [ ] **T8** : Chrome mobile + desktop OK.
- [ ] **T9** : Aucun secret dans le bundle frontend / `git status`.
- [ ] **T10** : Coût sous le plafond.
- [ ] **T11** : 112/911 bloqués + avertissement UI.
- [ ] **T12** : TwiML sans signature valide → refusé.

---

## 16. Questions ouvertes

1. **Numéro Twilio** : on démarre **sans** (Verified Caller ID seul, 0 $/mois) ou avec un numéro US (1,15 $/mois, meilleure attestation) ?
2. **Allowlist** : quels pays/numéros autoriser ? (FR + US par défaut ?)
3. **Identité** du device navigateur : `gary` ?
4. **SMS d'attestation** : on le garde en option (téléphone présent) ou on l'enlève ?
5. **Trial ou payant** : le compte est-il déjà upgradé ?
6. **P3** : tu veux Asterisk/GSM un jour, ou le Voice SDK suffit ?

---

## 17. Annexe — TwiML & token

### 17.1 TwiML minimal

```xml
<?xml version="1.0" encoding="UTF-8"?>
<Response>
  <Dial callerId="+33612345678" timeLimit="1800">
    <Number>+33698765432</Number>
  </Dial>
</Response>
```

### 17.2 Payload du token (conceptuel)

```json
{
  "jti": "SK...-1733...",
  "grants": {
    "identity": "gary",
    "voice": {
      "outgoing": { "applicationSid": "APxxxxxxxx" },
      "incoming": { "allow": false }
    }
  },
  "iat": 1733...,
  "exp": 1733...
}
```

### 17.3 `.env.voice.example`

```env
# --- Twilio ---
TWILIO_ACCOUNT_SID=ACxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
TWILIO_API_KEY=SKxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
TWILIO_API_SECRET=xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
TWILIO_TWIML_APP_SID=APxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
TWILIO_AUTH_TOKEN=xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx   # pour valider X-Twilio-Signature

# --- Numéro / CLI ---
VOICE_CALLER_ID=+33612345678        # Verified Caller ID (ton vrai numéro)
VOICE_DID=                          # optionnel, si tu achètes un numéro Twilio
VOICE_IDENTITY=gary

# --- Sécurité ---
VOICE_ALLOWED_COUNTRIES=FR,US
VOICE_MAX_CALL_MINUTES=30
VOICE_RATE_LIMIT_PER_HOUR=10
VOICE_BLOCK_EMERGENCY=true
```

### 17.4 Option P3 — Asterisk

L'architecture Asterisk + SIP trunk + WebRTC de la v1 reste valable pour l'entrant, l'IVR, le voicemail et la passerelle GSM. On la reprendra en P3, avec `chan_pjsip` WSS + DTLS-SRTP + TURN (coturn) + JsSIP/SIP.js. Aucune action en P1.
