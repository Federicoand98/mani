import { api, ApiError, approvalsApi, foldersApi, setPageFolder } from './api/client.ts';
import type { ActiveFolder, Health, Provider } from './api/types.ts';

export type Connection = 'checking' | 'ok' | 'offline' | 'signed-out';

// One shared state for the shell: is mani there, who is it, which providers exist.
export const app = $state({
	connection: 'checking' as Connection,
	health: null as Health | null,
	// The folder this page shows, the first one mani named. moved: another tab opened
	// another folder since, and mani refuses what this page asks (M8.5-7).
	folder: '',
	moved: false,
	folders: null as ActiveFolder | null,
	providers: [] as Provider[],
	providersLoaded: false,
	// Approvals waiting for a Decision, for the sidebar and the tab title (M6-10).
	approvals: 0
});

export const enabledProviders = () => app.providers.filter((p) => p.enabled);

function hasMoved(e: unknown): boolean {
	const moved = e instanceof ApiError && e.status === 412;
	if (moved) app.moved = true;
	return moved;
}

function classify(e: unknown): Connection {
	if (e instanceof ApiError && e.status === 401) return 'signed-out';
	if (hasMoved(e)) return 'ok';
	return 'offline';
}

export async function checkHealth() {
	try {
		app.health = await api.health();
		if (!app.folder) setPageFolder((app.folder = app.health.dir));
		app.moved = app.health.dir !== app.folder;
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
	} catch (e) {
		hasMoved(e); // otherwise keep the last count
	}
}

/** The folder menu, and what stops when the folder changes. */
export async function loadFolders(): Promise<boolean> {
	try {
		app.folders = await foldersApi.active();
		return true;
	} catch {
		return false; // the menu keeps what it had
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
