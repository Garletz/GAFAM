<script lang="ts">
  import { onMount, onDestroy } from 'svelte';

  let {
    vpcUrl = '',
    sessionToken = ''
  }: {
    vpcUrl: string;
    sessionToken: string;
  } = $props();

  type CallState = 'idle' | 'preparing' | 'ringing' | 'connected' | 'ended' | 'error';

  let to = $state('');
  let callState: CallState = $state('idle');
  let error = $state('');
  let notice = $state('');
  let callerId = $state('');
  let enabled = $state(false);
  let loadingConfig = $state(true);
  let call: any = null;
  let device: any = null;
  let startedAt = $state(0);
  let elapsed = $state(0);
  let timer: ReturnType<typeof setInterval> | null = null;
  let history: Array<Record<string, any>> = $state([]);
  let micCount = $state(-1);
  let testState: 'idle' | 'sending' | 'sent' | 'error' = $state('idle');

  const statusLabel: Record<CallState, string> = {
    idle: 'Prêt',
    preparing: 'Préparation…',
    ringing: 'Sonnerie…',
    connected: 'En communication',
    ended: 'Terminé',
    error: 'Erreur'
  };

  function errText(e: any): string {
    if (!e) return 'Erreur inconnue';
    if (typeof e === 'string') return e;
    const code = e.code ? `(${e.code}) ` : '';
    return `${code}${e.description || e.message || e.explanation || e.name || 'Erreur Twilio'}`;
  }

  function q(): string {
    return new URLSearchParams({ vpcUrl, token: sessionToken }).toString();
  }

  async function loadConfig() {
    loadingConfig = true;
    error = '';
    try {
      const res = await fetch(`/api/voice/config?${q()}`);
      const data: any = await res.json();
      if (!res.ok) {
        error = data.error || 'Voice indisponible';
        enabled = false;
      } else {
        enabled = !!data.enabled;
        callerId = data.caller_id || '';
        if (!enabled) {
          error = 'Voice non configuré : ajoute les identifiants Twilio dans .env.voice sur le VPC.';
        }
      }
    } catch (e: any) {
      error = errText(e);
    } finally {
      loadingConfig = false;
    }
  }

  async function loadHistory() {
    try {
      const res = await fetch(`/api/voice/calls?${q()}`);
      const data: any = await res.json();
      if (res.ok) history = data.calls || [];
    } catch {
      /* history is best-effort */
    }
  }

  async function checkMic() {
    try {
      const devices = await navigator.mediaDevices.enumerateDevices();
      micCount = devices.filter((d) => d.kind === 'audioinput').length;
      if (micCount === 0) {
        error =
          'Aucun microphone détecté sur cet appareil. Branche un micro USB ou un casque TRRS sur le Mac mini, puis recharge la page.';
      }
    } catch {
      micCount = -1;
    }
  }

  async function testCall() {
    error = '';
    notice = '';
    testState = 'sending';
    const dest = to.trim() || callerId;
    try {
      const res = await fetch(`/api/voice/test-call?${q()}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ to: dest })
      });
      const data: any = await res.json();
      if (!res.ok) {
        error = data.error || 'Test call failed';
        testState = 'error';
        return;
      }
      testState = 'sent';
      notice = `Test call envoyé à ${data.to} (${data.status}). Ton téléphone va sonner : tu entendras le message en anglais.`;
      loadHistory();
    } catch (e: any) {
      error = errText(e);
      testState = 'error';
    }
  }

  async function fetchToken(): Promise<string> {
    const res = await fetch(`/api/voice/token?${q()}`, { method: 'POST' });
    const data: any = await res.json();
    if (!res.ok) throw new Error(data.error || 'Token refusé');
    return data.token;
  }

  async function ensureDevice(): Promise<any> {
    if (device) {
      if (device.state && device.state !== 'registered') {
        try {
          await device.register();
        } catch {
          /* callNumber retries after a token refresh */
        }
      }
      return device;
    }
    let DeviceCtor: any;
    try {
      const mod: any = await import('@twilio/voice-sdk');
      DeviceCtor = mod.Device || mod.default?.Device || mod.default;
    } catch {
      throw new Error('SDK Twilio non chargé. Lance `npm install @twilio/voice-sdk` puis rebuild.');
    }
    if (!DeviceCtor) throw new Error('SDK Twilio introuvable');

    const token = await fetchToken();
    const d = new DeviceCtor(token, {
      logLevel: 'debug',
      closeProtection: true,
      codecPreferences: ['opus', 'pcmu'],
      edge: 'dublin'
    });
    d.on('registered', () => {
      callState = 'idle';
    });
    d.on('unregistered', () => {
      /* token refresh / network blip */
    });
    d.on('error', (e: any) => {
      error = errText(e);
      callState = 'error';
      stopTimer();
    });
    await d.register();
    device = d;
    return d;
  }

  async function callNumber() {
    const dest = to.trim();
    if (!dest) {
      error = 'Saisis un numéro au format international (+33…).';
      return;
    }
    if (micCount === 0) {
      error = 'Aucun microphone détecté. Branche un micro USB ou un casque TRRS, puis recharge la page.';
      return;
    }
    error = '';
    notice = '';
    callState = 'preparing';

    try {
      const d = await ensureDevice();
      // Fresh token per call: the VPC rate limit on /token then applies per call.
      try {
        const fresh = await fetchToken();
        await d.updateToken(fresh);
      } catch {
        /* keep the current token if refresh fails */
      }
      if (d.state && d.state !== 'registered') {
        await d.register();
      }

      const c = await d.connect({ params: { To: dest } });
      call = c;
      c.on('ringing', () => {
        callState = 'ringing';
      });
      c.on('accept', () => {
        callState = 'connected';
        startedAt = Date.now();
        elapsed = 0;
        startTimer();
      });
      c.on('disconnect', () => {
        stopTimer();
        callState = 'ended';
        call = null;
        loadHistory();
      });
      c.on('cancel', () => {
        stopTimer();
        callState = 'ended';
        call = null;
      });
      c.on('reject', () => {
        stopTimer();
        callState = 'ended';
        call = null;
      });
      c.on('error', (e: any) => {
        error = errText(e);
        callState = 'error';
        stopTimer();
      });
    } catch (e: any) {
      error = errText(e);
      callState = 'error';
    }
  }

  function hangup() {
    try {
      device?.disconnectAll();
    } catch {
      /* ignore */
    }
    stopTimer();
    callState = 'ended';
    call = null;
  }

  function startTimer() {
    stopTimer();
    timer = setInterval(() => {
      elapsed = Math.floor((Date.now() - startedAt) / 1000);
    }, 1000);
  }

  function stopTimer() {
    if (timer) {
      clearInterval(timer);
      timer = null;
    }
  }

  function fmtDuration(seconds: number): string {
    const m = Math.floor(seconds / 60);
    const s = seconds % 60;
    return `${m}:${s.toString().padStart(2, '0')}`;
  }

  function fmtDate(iso: string): string {
    try {
      return new Date(iso.replace(' ', 'T') + 'Z').toLocaleString(undefined, {
        month: 'short',
        day: 'numeric',
        hour: '2-digit',
        minute: '2-digit'
      });
    } catch {
      return iso;
    }
  }

  onMount(() => {
    loadConfig();
    loadHistory();
    checkMic();
  });

  onDestroy(() => {
    stopTimer();
    try {
      device?.destroy();
    } catch {
      /* ignore */
    }
  });
</script>

<div class="voice">
  <header class="voice__head">
    <div class="voice__head-left">
      <h3>Voice</h3>
      <span class="voice__sub">Twilio · appels depuis le navigateur</span>
    </div>
    <span class="voice__badge {callState}">{statusLabel[callState]}</span>
  </header>

  <div class="voice__notice">
    <strong>Urgences :</strong> ce service ne remplace pas un téléphone. Les numéros 112/911 sont bloqués et
    Twilio ne les supporte pas. En cas d'urgence réelle, utilise un autre téléphone.
  </div>

  {#if loadingConfig}
    <div class="voice__empty">Chargement de la configuration…</div>
  {:else}
    <div class="voice__card">
      <div class="voice__row">
        <label for="voice-to">Destinataire</label>
        <input
          id="voice-to"
          type="tel"
          inputmode="tel"
          autocomplete="tel"
          placeholder="+33 6 12 34 56 78"
          bind:value={to}
          disabled={callState === 'preparing' || callState === 'ringing' || callState === 'connected'}
          onkeydown={(e) => e.key === 'Enter' && callNumber()}
        />
      </div>

      <div class="voice__meta">
        <span>CLI affiché : <code>{callerId || '—'}</code></span>
        <span>
          Micro :
          <strong class:voice__mic-missing={micCount === 0}>
            {micCount < 0 ? '…' : micCount > 0 ? `${micCount} détecté(s)` : 'aucun'}
          </strong>
        </span>
        {#if callState === 'connected'}
          <span class="voice__timer">{fmtDuration(elapsed)}</span>
        {/if}
      </div>

      <div class="voice__actions">
        {#if callState === 'connected' || callState === 'ringing'}
          <button type="button" class="btn-danger" onclick={hangup}>Raccrocher</button>
        {:else}
          <button
            type="button"
            class="btn-primary"
            onclick={callNumber}
            disabled={!enabled || callState === 'preparing' || !to.trim() || micCount === 0}
          >
            {callState === 'preparing' ? 'Connexion…' : 'Appeler'}
          </button>
        {/if}
        <button
          type="button"
          class="btn-test"
          onclick={testCall}
          disabled={!enabled || testState === 'sending'}
        >
          {testState === 'sending' ? 'Test en cours…' : 'Test call'}
        </button>
        <button type="button" class="btn-ghost" onclick={() => { loadConfig(); loadHistory(); }}>
          Rafraîchir
        </button>
      </div>

      {#if error}
        <p class="voice__error">{error}</p>
      {/if}
      {#if notice}
        <p class="voice__notice-text">{notice}</p>
      {/if}
      {#if !enabled && !error}
        <p class="voice__hint">Configure Twilio sur le VPC pour activer les appels.</p>
      {/if}
    </div>

    <details class="voice__info">
      <summary>Comment ça marche</summary>
      <p>
        Ton numéro vérifié <code>{callerId || '—'}</code> est utilisé comme caller ID.
        Les appels navigateur passent par Twilio puis ton VPC GAFAM. Le bouton
        <strong>Test call</strong> t'appelle sur ton mobile et joue un message en anglais
        expliquant le relay et le numéro. Les urgences 112/911 sont bloquées.
      </p>
    </details>

    <div class="voice__history">
      <div class="voice__history-title">Derniers appels</div>
      {#if history.length === 0}
        <div class="voice__empty">Aucun appel pour l'instant.</div>
      {:else}
        {#each history as item}
          <div class="voice__call">
            <div class="voice__call-main">
              <span class="voice__call-to">{item.to || '—'}</span>
              <span class="voice__call-status {item.status}">{item.status || '—'}</span>
            </div>
            <div class="voice__call-meta">
              <span>{item.caller_id || '—'}</span>
              <span>{item.duration_sec ? fmtDuration(item.duration_sec) : '0:00'}</span>
              <span>{item.started_at ? fmtDate(item.started_at) : ''}</span>
            </div>
          </div>
        {/each}
      {/if}
    </div>
  {/if}
</div>

<style>
  .voice {
    display: flex;
    flex-direction: column;
    height: 100%;
    background: #fff;
    overflow: hidden;
  }

  .voice__head {
    padding: 10px 16px;
    border-bottom: 1px solid #dfe1e5;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    flex-shrink: 0;
  }

  .voice__head-left {
    display: flex;
    align-items: baseline;
    gap: 8px;
    min-width: 0;
  }

  .voice__head h3 {
    margin: 0;
    font-size: 15px;
    font-weight: 600;
    color: #202124;
  }

  .voice__sub {
    font-size: 11px;
    color: #80868b;
  }

  .voice__badge {
    font-size: 10.5px;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    padding: 3px 8px;
    border-radius: 999px;
    background: #f1f3f4;
    color: #5f6368;
    white-space: nowrap;
  }

  .voice__badge.connected {
    background: #e6f4ea;
    color: #137333;
  }

  .voice__badge.ringing,
  .voice__badge.preparing {
    background: #fef7e0;
    color: #b06000;
  }

  .voice__badge.error {
    background: #fce8e6;
    color: #c5221f;
  }

  .voice__notice {
    margin: 10px 16px 0;
    padding: 10px 12px;
    border: 1px solid #fce8e6;
    background: #fef7f7;
    color: #8c1d18;
    border-radius: 8px;
    font-size: 12px;
    line-height: 1.45;
    flex-shrink: 0;
  }

  .voice__card {
    margin: 12px 16px;
    padding: 14px;
    border: 1px solid #dfe1e5;
    border-radius: 10px;
    display: flex;
    flex-direction: column;
    gap: 12px;
    flex-shrink: 0;
  }

  .voice__row {
    display: flex;
    flex-direction: column;
    gap: 6px;
  }

  .voice__row label {
    font-size: 11px;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: #80868b;
  }

  .voice__row input {
    padding: 10px 12px;
    border: 1px solid #dadce0;
    border-radius: 6px;
    font-size: 16px;
    font-family: ui-monospace, 'SF Mono', Menlo, monospace;
    color: #202124;
  }

  .voice__row input:focus {
    outline: none;
    border-color: #202124;
  }

  .voice__meta {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    font-size: 12px;
    color: #5f6368;
  }

  .voice__meta code {
    font-family: ui-monospace, 'SF Mono', Menlo, monospace;
    font-size: 12px;
    color: #202124;
  }

  .voice__timer {
    font-family: ui-monospace, 'SF Mono', Menlo, monospace;
    font-weight: 700;
    color: #137333;
  }

  .voice__mic-missing {
    color: #c5221f;
  }

  .voice__actions {
    display: flex;
    gap: 8px;
    flex-wrap: wrap;
  }

  .btn-primary {
    padding: 10px 16px;
    border: none;
    border-radius: 6px;
    background: #202124;
    color: #fff;
    font-size: 13px;
    font-weight: 700;
    cursor: pointer;
  }

  .btn-primary:disabled {
    opacity: 0.45;
    cursor: not-allowed;
  }

  .btn-danger {
    padding: 10px 16px;
    border: none;
    border-radius: 6px;
    background: #c5221f;
    color: #fff;
    font-size: 13px;
    font-weight: 700;
    cursor: pointer;
  }

  .btn-ghost {
    padding: 10px 14px;
    border: 1px solid #dfe1e5;
    border-radius: 6px;
    background: #fff;
    color: #5f6368;
    font-size: 13px;
    font-weight: 600;
    cursor: pointer;
  }

  .btn-ghost:hover {
    background: #f1f3f4;
  }

  .btn-test {
    padding: 10px 14px;
    border: 1px solid #1a73e8;
    border-radius: 6px;
    background: #fff;
    color: #1a73e8;
    font-size: 13px;
    font-weight: 600;
    cursor: pointer;
  }

  .btn-test:hover {
    background: #e8f0fe;
  }

  .btn-test:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .voice__error {
    margin: 0;
    padding: 8px 10px;
    font-size: 12px;
    color: #d93025;
    background: #fce8e6;
    border-radius: 6px;
  }

  .voice__notice-text {
    margin: 0;
    font-size: 12px;
    color: #5f6368;
  }

  .voice__hint {
    margin: 0;
    font-size: 12px;
    color: #80868b;
  }

  .voice__info {
    margin: 0 16px 12px;
    padding: 10px 12px;
    border: 1px solid #dfe1e5;
    border-radius: 8px;
    font-size: 12px;
    color: #5f6368;
    flex-shrink: 0;
  }

  .voice__info summary {
    cursor: pointer;
    font-weight: 700;
    color: #202124;
  }

  .voice__info p {
    margin: 8px 0 0;
    line-height: 1.5;
  }

  .voice__info code {
    font-family: ui-monospace, 'SF Mono', Menlo, monospace;
    color: #202124;
  }

  .voice__empty {
    padding: 18px 16px;
    text-align: center;
    color: #9aa0a6;
    font-size: 12.5px;
  }

  .voice__history {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    border-top: 1px solid #f1f3f4;
  }

  .voice__history-title {
    padding: 8px 16px;
    font-size: 11px;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: #80868b;
    position: sticky;
    top: 0;
    background: #fff;
    border-bottom: 1px solid #f1f3f4;
  }

  .voice__call {
    padding: 10px 16px;
    border-bottom: 1px solid #f8f9fa;
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .voice__call-main {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
  }

  .voice__call-to {
    font-family: ui-monospace, 'SF Mono', Menlo, monospace;
    font-size: 13px;
    font-weight: 600;
    color: #202124;
  }

  .voice__call-status {
    font-size: 10.5px;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: #5f6368;
  }

  .voice__call-status.completed {
    color: #137333;
  }

  .voice__call-status.failed,
  .voice__call-status.busy,
  .voice__call-status.no-answer {
    color: #c5221f;
  }

  .voice__call-meta {
    display: flex;
    gap: 10px;
    font-size: 11px;
    color: #9aa0a6;
    font-family: ui-monospace, 'SF Mono', Menlo, monospace;
    flex-wrap: wrap;
  }
</style>
