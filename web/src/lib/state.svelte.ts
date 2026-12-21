import { api, ApiError, approvalsApi } from './api/client.ts';
import type { Health, Provider } from './api/types.ts';

export type Connection = 'checking' | 'ok' | 'offline' | 'signed-out';

// One shared state for the shell: is mani there, who is it, which providers exist.
export const app = $state({
	connection: 'checking' as Connection,
	health: null as Health | null,
	providers: [] as Provider[],
	providersLoaded: false,
	// Approvals waiting for a Decision, for the sidebar and the tab title (M6-10).
	approvals: 0
});

export const enabledProviders = () => app.providers.filter((p) => p.enabled);

function classify(e: unknown): Connection {
	if (e instanceof ApiError && e.status === 401) return 'signed-out';
	return 'offline';
}

export async function checkHealth() {
	try {
		app.health = await api.health();
		app.connection = 'ok';
	} catch (e) {
		app.connection = classify(e);
	}
}

export async function loadProviders() {
	try {
		app.providers = (await api.providers()).providers;
		app.providersLoaded = true;
	} catch (e) {
		app.connection = classify(e);
	}
}

// Polled by the layout every 3 s while the tab is visible (M5-5, M6-10).
// A failed poll keeps the last count: the offline banner already says why.
export async function loadApprovals() {
	try {
		app.approvals = (await approvalsApi.list()).approvals.length;
	} catch {
		// keep the last count
	}
}

// Page titles are "Name - mani", led by "(N) " while approvals wait (M6-10).
export const pageTitle = (name: string) => (app.approvals > 0 ? `(${app.approvals}) ` : '') + `${name} - mani`;

export type Toast = { id: number; text: string };
export const toasts = $state<Toast[]>([]);
let seq = 0;

export function toast(text: string) {
	const id = ++seq;
	toasts.push({ id, text });
	setTimeout(() => {
		const i = toasts.findIndex((t) => t.id === id);
		if (i >= 0) toasts.splice(i, 1);
	}, 3500);
}
