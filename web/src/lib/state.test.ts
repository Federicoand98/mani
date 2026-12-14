import { afterEach, describe, expect, it, vi } from 'vitest';
import { app, loadApprovals, pageTitle } from './state.svelte.ts';

afterEach(() => {
	vi.unstubAllGlobals();
	app.approvals = 0;
});

describe('pageTitle', () => {
	it('is "<page> - mani" with nothing waiting', () => {
		expect(pageTitle('Runs')).toBe('Runs - mani');
	});

	it('leads with the number of approvals waiting (M6-10)', () => {
		app.approvals = 3;
		expect(pageTitle('Runs')).toBe('(3) Runs - mani');
	});
});

describe('loadApprovals', () => {
	it('counts the approvals waiting', async () => {
		const body = { approvals: [{ id: 'a' }, { id: 'b' }] };
		vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify(body), { status: 200 })));
		await loadApprovals();
		expect(app.approvals).toBe(2);
	});

	it('keeps the last count when mani does not answer', async () => {
		app.approvals = 1;
		vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')));
		await loadApprovals();
		expect(app.approvals).toBe(1);
	});
});
