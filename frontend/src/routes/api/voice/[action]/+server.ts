import { json } from '@sveltejs/kit';
import type { RequestHandler } from './$types';

// /api/voice/[action]
//
// Session actions (token, config, calls) are proxied to the VPC with the
// session bearer token. Twilio actions (twiml, status) are the public webhook
// target: Twilio calls them on the Worker domain, and we forward the raw form
// body + signature to the VPC, which performs the signature check and returns
// TwiML.

const SESSION_ACTIONS = new Set(['token', 'config', 'calls', 'test-call']);
const TWILIO_ACTIONS = new Set(['twiml', 'status']);

type ProxyOpts = {
	action: string;
	method: 'GET' | 'POST';
	vpcUrl: string;
	sessionToken?: string;
	body?: string;
	contentType?: string;
	extraHeaders?: Record<string, string>;
	raw?: boolean;
};

function upstreamPath(action: string): string {
	return SESSION_ACTIONS.has(action) ? `/api/web/voice/${action}` : `/api/voice/${action}`;
}

function safeJSON(text: string): any {
	try {
		return JSON.parse(text);
	} catch {
		return { error: text || 'Upstream error' };
	}
}

async function vpcProxy(opts: ProxyOpts): Promise<Response> {
	const base = opts.vpcUrl.replace(/\/+$/, '');
	const parsed = new URL(base);
	const host = parsed.hostname;
	const port = parseInt(parsed.port) || 5150;
	const path = upstreamPath(opts.action);

	const lines: string[] = [
		`${opts.method} ${path} HTTP/1.1`,
		`Host: ${host}`,
		`Connection: close`
	];
	if (opts.sessionToken) lines.push(`Authorization: Bearer ${opts.sessionToken}`);
	if (opts.contentType) lines.push(`Content-Type: ${opts.contentType}`);
	if (opts.body) lines.push(`Content-Length: ${new TextEncoder().encode(opts.body).length}`);
	for (const [k, v] of Object.entries(opts.extraHeaders || {})) {
		if (v) lines.push(`${k}: ${v}`);
	}
	lines.push('', '');
	const requestText = opts.body ? lines.join('\r\n') + opts.body : lines.join('\r\n');

	const finish = (status: number, body: string) => {
		if (opts.raw) {
			return new Response(body, {
				status,
				headers: { 'content-type': 'text/xml; charset=utf-8' }
			});
		}
		return json(safeJSON(body), { status });
	};

	try {
		// @ts-ignore — Cloudflare Workers runtime only
		const { connect } = await import(/* @vite-ignore */ 'cloudflare:sockets');
		const socket = connect(`${host}:${port}`);
		const writer = socket.writable.getWriter();
		await writer.write(new TextEncoder().encode(requestText));
		writer.releaseLock();

		const reader = socket.readable.getReader();
		const decoder = new TextDecoder();
		let raw = '';
		while (true) {
			const { done, value } = await reader.read();
			if (done) break;
			raw += decoder.decode(value, { stream: true });
		}

		const split = raw.indexOf('\r\n\r\n');
		if (split === -1) return finish(502, 'Malformed HTTP response from VPC');
		const statusLine = raw.split('\r\n')[0];
		const status = parseInt(statusLine.split(' ')[1] || '502');
		const body = raw.slice(split + 4).trim();
		return finish(status, body);
	} catch (socketError: any) {
		// Local dev (Node) fallback — no browser restriction on HTTP.
		try {
			const headers: Record<string, string> = {};
			if (opts.sessionToken) headers['Authorization'] = `Bearer ${opts.sessionToken}`;
			if (opts.contentType) headers['Content-Type'] = opts.contentType;
			Object.assign(headers, opts.extraHeaders || {});
			const res = await fetch(`${base}${path}`, {
				method: opts.method,
				headers,
				body: opts.body
			});
			return finish(res.status, await res.text());
		} catch (fetchError: any) {
			return finish(500, `VPC unreachable: ${socketError?.message || fetchError?.message || 'unknown'}`);
		}
	}
}

export const GET: RequestHandler = async ({ params, url, request, platform }) => {
	const action = params.action;
	if (SESSION_ACTIONS.has(action)) {
		const vpcUrl = url.searchParams.get('vpcUrl');
		const token = url.searchParams.get('token');
		if (!vpcUrl || !token) return json({ error: 'Missing vpcUrl/token' }, { status: 400 });
		return vpcProxy({ action, method: 'GET', vpcUrl, sessionToken: token });
	}
	if (TWILIO_ACTIONS.has(action)) {
		const vpcUrl = (platform?.env as any)?.VOICE_VPC_URL || '';
		if (!vpcUrl) return new Response('voice VPC not configured', { status: 503 });
		const extraHeaders: Record<string, string> = {
			'X-Forwarded-Proto': url.protocol.replace(':', ''),
			'X-Forwarded-Host': url.host
		};
		const sig = request.headers.get('x-twilio-signature');
		if (sig) extraHeaders['X-Twilio-Signature'] = sig;
		return vpcProxy({ action, method: 'GET', vpcUrl, raw: true, extraHeaders });
	}
	return json({ error: 'unknown voice action' }, { status: 404 });
};

export const POST: RequestHandler = async ({ params, url, request, platform }) => {
	const action = params.action;
	const body = await request.text();
	const contentType = request.headers.get('content-type') || '';

	if (SESSION_ACTIONS.has(action)) {
		const vpcUrl = url.searchParams.get('vpcUrl');
		const token = url.searchParams.get('token');
		if (!vpcUrl || !token) return json({ error: 'Missing vpcUrl/token' }, { status: 400 });
		return vpcProxy({ action, method: 'POST', vpcUrl, sessionToken: token, body, contentType });
	}
	if (TWILIO_ACTIONS.has(action)) {
		const vpcUrl = (platform?.env as any)?.VOICE_VPC_URL || '';
		if (!vpcUrl) return new Response('voice VPC not configured', { status: 503 });
		const extraHeaders: Record<string, string> = {
			'X-Forwarded-Proto': url.protocol.replace(':', ''),
			'X-Forwarded-Host': url.host
		};
		const sig = request.headers.get('x-twilio-signature');
		if (sig) extraHeaders['X-Twilio-Signature'] = sig;
		return vpcProxy({ action, method: 'POST', vpcUrl, body, contentType, raw: true, extraHeaders });
	}
	return json({ error: 'unknown voice action' }, { status: 404 });
};
