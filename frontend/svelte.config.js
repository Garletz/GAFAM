import adapter from '@sveltejs/adapter-cloudflare';

/** @type {import('@sveltejs/kit').Config} */
const config = {
	compilerOptions: {
		// Force runes mode for the project, except for libraries. Can be removed in svelte 6.
		runes: ({ filename }) => filename.split(/[/\\]/).includes('node_modules') ? undefined : true
	},
	kit: {
		adapter: adapter(),
		// Twilio posts cross-origin form-encoded webhooks to /api/voice/*.
		// The app authenticates with Bearer tokens (not cookies), so the origin
		// check would only break the webhooks without adding CSRF safety.
		csrf: { checkOrigin: false }
	}
};

export default config;
