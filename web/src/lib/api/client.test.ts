import { afterEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError, approvalsApi, call, notesApi } from './client.ts';

function respond(status: number, body: unknown) {
	return vi.fn().mockResolvedValue(new Response(body === undefined ? null : JSON.stringify(body), { status }));
}

afterEach(() => vi.unstubAllGlobals());

describe('call', () => {
	it('sends JSON and returns the decoded answer', async () => {
		const f = respond(200, { name: 'ollama', enabled: true });
		vi.stubGlobal('fetch', f);

		const p = await api.saveProvider('ollama', { baseUrl: 'http://box:11434' });

		expect(p.enabled).toBe(true);
		const [url, init] = f.mock.calls[0];
		expect(url).toBe('/api/providers/ollama');
		expect(init.method).toBe('PUT');
		expect(init.headers).toEqual({ 'Content-Type': 'application/json' });
		expect(JSON.parse(init.body)).toEqual({ baseUrl: 'http://box:11434' });
	});

	it('carries the server message on an error status', async () => {
		vi.stubGlobal('fetch', respond(400, { error: 'OpenAI needs an API key' }));
		await expect(api.saveProvider('openai', {})).rejects.toMatchObject({ status: 400, message: 'OpenAI needs an API key' });
	});

	it('falls back to the status text when the body is not JSON', async () => {
		vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('boom', { status: 502, statusText: 'Bad Gateway' })));
		await expect(call('GET', '/x')).rejects.toMatchObject({ status: 502, message: '502 Bad Gateway' });
	});

	it('reports status 0 when mani does not answer', async () => {
		vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')));
		const err = (await call('GET', '/health').catch((e) => e)) as ApiError;
		expect(err).toBeInstanceOf(ApiError);
		expect(err.status).toBe(0);
	});

	it('sends no body and no content type on a GET', async () => {
		const f = respond(200, { providers: [] });
		vi.stubGlobal('fetch', f);
		await api.providers();
		expect(f.mock.calls[0][1].body).toBeUndefined();
		expect(f.mock.calls[0][1].headers).toEqual({});
	});

	it('escapes the provider name in the path', async () => {
		const f = respond(200, { models: [] });
		vi.stubGlobal('fetch', f);
		await api.models('a/b');
		expect(f.mock.calls[0][0]).toBe('/api/providers/a%2Fb/models');
	});
});

describe('notesApi', () => {
	it('puts the manifest path in one segment, and the note in the next', async () => {
		const f = vi.fn().mockImplementation(async () => new Response('{}'));
		vi.stubGlobal('fetch', f);
		const body = { text: 'x', version: 'v1', force: false };
		await notesApi.list('agents/a.yaml');
		await notesApi.get('agents/a.yaml', 'my notes.md');
		await notesApi.save('agents/a.yaml', 'NOTES.md', body);
		await notesApi.remove('agents/a.yaml', 'NOTES.md');
		const at = '/api/notes/agents%2Fa.yaml';
		expect(f.mock.calls.map(([url, init]) => [init.method, url])).toEqual([
			['GET', at], ['GET', at + '/my%20notes.md'], ['PUT', at + '/NOTES.md'], ['DELETE', at + '/NOTES.md']
		]);
		expect(JSON.parse(f.mock.calls[2][1].body)).toEqual(body);
	});
});

describe('approvalsApi', () => {
	it('posts the decision for one request', async () => {
		const f = respond(204, undefined);
		vi.stubGlobal('fetch', f);
		await approvalsApi.decide('a/b', 'deny');
		const [url, init] = f.mock.calls[0];
		expect(url).toBe('/api/approvals/a%2Fb');
		expect(init.method).toBe('POST');
		expect(JSON.parse(init.body)).toEqual({ decision: 'deny' });
	});
});
