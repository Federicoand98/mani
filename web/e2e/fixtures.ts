import { test as base } from '@playwright/test';
import { spawn } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { createHash, randomBytes } from 'node:crypto';
import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http';
import type { AddressInfo } from 'node:net';
import { dirname, join, resolve } from 'node:path';

const BIN = resolve(process.env.MANI_BIN ?? join(import.meta.dirname, '../../build/mani'));

export type Mani = {
	url: string; // base URL, without the token
	link: string; // the one-time sign-in link mani printed
	ollama: string; // a fake Ollama with two models
	mcp: string; // a fake remote MCP server (Streamable HTTP) at /mcp
	oauth: string; // a fake remote MCP server that wants OAuth, at /mcp
	home: string; // the user's home for this test: config.json, auth.json and, without --dir, mani/
};

// The manifest agent-builder proposes in the fake Ollama; "every day" in the request adds a schedule.
const coffeeCounter = (bash: 'allow' | 'ask', daily: boolean) => `identity:
  name: coffee-counter
  description: "Counts the coffee in the notes"
  provider: ollama
  model: "qwen3.5:9b"
  prompt: "Count the coffee."
capabilities:
  tools: [read, bash]
context:
  inject: false
policy:
  tools:
    default: ask
    read: allow
    bash: ${bash}
${daily ? 'run:\n  triggers:\n    - { type: daily, at: "07:30", prompt: "Count the coffee" }\n' : ''}`;

// A fake Ollama: two models, and /api/chat streaming one word per chunk. A
// message containing "slow" streams a word every 400 ms; one containing "code"
// gets a fenced code block back; "note NAME: TEXT" writes TEXT in the note NAME.
// /__last returns the last chat request.
function fakeOllama(): Promise<Server> {
	let last = '';
	const requests: unknown[] = [];
	const s = createServer((req, res) => {
		if (req.url === '/api/tags') {
			res.setHeader('Content-Type', 'application/json');
			res.end(JSON.stringify({ models: [{ name: 'qwen3.5:9b' }, { name: 'llama3.2:3b' }] }));
			return;
		}
		if (req.url === '/api/show') {
			let body = '';
			req.on('data', (d) => (body += d));
			req.on('end', () => {
				const model = JSON.parse(body).model;
				res.setHeader('Content-Type', 'application/json');
				res.end(JSON.stringify({ model_info: model === 'unknown-model' ? {} : { 'llama.context_length': 8192 } }));
			});
			return;
		}
		if (req.url === '/__last') {
			res.end(last);
			return;
		}
		if (req.url === '/__requests') {
			res.setHeader('Content-Type', 'application/json');
			res.end(JSON.stringify(requests));
			return;
		}
		if (req.url === '/api/chat') {
			let body = '';
			req.on('data', (d) => (body += d));
			req.on('end', async () => {
				last = body;
				const request = JSON.parse(body);
				requests.push(request);
				if (request.stream === false) {
					res.setHeader('Content-Type', 'application/json');
					res.end(JSON.stringify({
						message: { role: 'assistant', content: 'Hello there, friend' }, done: true,
						done_reason: 'stop', prompt_eval_count: 12, eval_count: 4
					}));
					return;
				}
				const msgs = request.messages as { role: string; content: string }[];
				const said = msgs.filter((m) => m.role === 'user').at(-1)?.content ?? '';
				// A model that uses tools: "read notes" reads notes.txt, "run" runs a
				// command; after a tool result it reports it.
				const lastMsg = msgs.at(-1)!;
				// "delegate NAME: TASK" hands TASK to NAME, "write it" writes out.txt. A
				// model called no-tools… refuses a request that carries tools, after 3 s if
				// the message contains "slow".
				if (String(request.model).startsWith('no-tools') && request.tools?.length) {
					res.statusCode = 400;
					const refusal = JSON.stringify({ error: `registry.ollama.ai/library/${request.model} does not support tools` });
					setTimeout(() => res.end(refusal), said.includes('slow') ? 3000 : 0);
					return;
				}
				// "create an agent…" goes to agent-builder, which proposes coffee-counter with bash
				// on allow and, once the error names bash, again with bash on ask.
				const has = (tool: string) => request.tools?.some((t: { function: { name: string } }) => t.function.name === tool);
				const tries = msgs.length - 1 - msgs.findLastIndex((m) => m.role === 'user');
				const fixes = tries > 0 && msgs.filter((m) => m.role === 'tool').length === 1 && lastMsg.content.includes('bash');
				const proposes = has('propose_agent') && said.startsWith('create an agent') && (tries === 0 || fixes);
				const handOver = said.startsWith('create an agent') ? [said, 'agent-builder', said] : said.match(/^delegate ([^:]+): (.+)$/s);
				const note = said.match(/^note (\S+): (.+)$/s);
				const toolCall = proposes
					? {
							name: 'propose_agent',
							arguments: {
								manifest: coffeeCounter(fixes ? 'ask' : 'allow', said.includes('every day')),
								summary: 'Counts the coffee you still have to buy.',
								assumptions: ['The notes are in notes.txt']
							}
						}
					: lastMsg.role === 'user' && handOver
						? { name: 'delegate', arguments: { agent: handOver[1], task: handOver[2] } }
					: lastMsg.role === 'user' && note
						? { name: 'notes_write', arguments: { name: note[1], action: 'replace', content: note[2] } }
						: lastMsg.role === 'user' && said.includes('write it')
							? { name: 'write', arguments: { path: 'out.txt', content: 'written' } }
					: lastMsg.role === 'user' && said.includes('read notes')
						? { name: 'read', arguments: { path: 'notes.txt' } }
						: lastMsg.role === 'user' && said.includes('run it')
							? { name: 'bash', arguments: { command: 'echo hello-from-bash' } }
							: lastMsg.role === 'user' && said.includes('search docs')
								? { name: 'search', arguments: { query: 'mani' } }
								: null;
				if (toolCall || lastMsg.role === 'tool') {
					res.setHeader('Content-Type', 'application/x-ndjson');
					const message = toolCall
						? { role: 'assistant', content: '', tool_calls: [{ function: toolCall }] }
						: { role: 'assistant', content: 'The tool said: ' + lastMsg.content.trim() };
					res.write(JSON.stringify({ message, done: false }) + '\n');
					res.end(JSON.stringify({ message: { role: 'assistant', content: '' }, done: true, done_reason: 'stop' }) + '\n');
					return;
				}
				const reply = said.includes('code')
					? 'Here it is:\n\n```js\nconsole.log(1)\n```'
					: said.includes('slow')
						? 'One two three four five six seven eight nine ten'
						: 'Hello there, friend';
				const words = reply.split(/(?<= )/);
				res.setHeader('Content-Type', 'application/x-ndjson');
				for (const w of words) {
					if (res.destroyed) return;
					res.write(JSON.stringify({ message: { role: 'assistant', content: w }, done: false }) + '\n');
					await new Promise((r) => setTimeout(r, said.includes('slow') ? 400 : 10));
				}
				res.end(JSON.stringify({ message: { role: 'assistant', content: '' }, done: true, done_reason: 'stop', prompt_eval_count: 12, eval_count: 4 }) + '\n');
			});
			return;
		}
		res.statusCode = 404;
		res.end('not found');
	});
	return new Promise((ok) => s.listen(0, '127.0.0.1', () => ok(s)));
}

const mcpTools = [
	{ name: 'search', description: 'Search the docs', inputSchema: { type: 'object', properties: { query: { type: 'string' } } } },
	{ name: 'fetch_page', description: 'Fetch one docs page', inputSchema: { type: 'object', properties: { path: { type: 'string' } } } }
];

// answerMCP answers one JSON-RPC message of Streamable HTTP with plain JSON, no
// sessions: two tools, and "search" answers "found: <query>".
function answerMCP(req: IncomingMessage, res: ServerResponse) {
	let body = '';
	req.on('data', (d) => (body += d));
	req.on('end', () => {
		let msg;
		try {
			msg = JSON.parse(body);
		} catch {
			res.statusCode = 400;
			res.end('bad json');
			return;
		}
		if (msg.id === undefined) {
			res.statusCode = 202; // a notification
			res.end();
			return;
		}
		const result =
			msg.method === 'initialize'
				? { protocolVersion: msg.params.protocolVersion, capabilities: { tools: {} }, serverInfo: { name: 'fake-docs', version: '1.0.0' } }
				: msg.method === 'tools/list'
					? { tools: mcpTools }
					: msg.method === 'tools/call'
						? { content: [{ type: 'text', text: 'found: ' + msg.params?.arguments?.query }] }
						: undefined;
		res.setHeader('Content-Type', 'application/json');
		res.end(JSON.stringify(result ? { jsonrpc: '2.0', id: msg.id, result } : { jsonrpc: '2.0', id: msg.id, error: { code: -32601, message: 'method not found' } }));
	});
}

// A fake remote MCP server: 405 on the optional GET stream. It wants
// "Authorization: Bearer s3cret" (401 otherwise). /__auth returns every
// Authorization header it saw.
function fakeMCP(): Promise<Server> {
	const auth: string[] = [];
	const s = createServer((req, res) => {
		if (req.url === '/__auth') {
			res.setHeader('Content-Type', 'application/json');
			res.end(JSON.stringify(auth));
			return;
		}
		if (req.url !== '/mcp' || req.method !== 'POST') {
			res.statusCode = req.url === '/mcp' ? 405 : 404;
			res.end();
			return;
		}
		auth.push(req.headers.authorization ?? '');
		if (req.headers.authorization !== 'Bearer s3cret') {
			res.statusCode = 401;
			res.end('unauthorized');
			return;
		}
		answerMCP(req, res);
	});
	return new Promise((ok) => s.listen(0, '127.0.0.1', () => ok(s)));
}

// A fake remote MCP server that wants OAuth, and its auth server, on one origin.
// /mcp answers 401 with a challenge until it gets a token /token gave out. The
// auth server offers Dynamic Client Registration ("dcr-client"); POST /__no-dcr
// turns it off, and then only the manual client "manual-client" with secret
// "manual-secret" is known. /authorize signs in at once: it redirects back with
// a code, bound to the PKCE challenge, logging the redirect and the resource. /__log returns what happened, in order.
function fakeOAuthMCP(): Promise<Server> {
	let dcr = true;
	const log: string[] = [];
	const codes = new Map<string, { client: string; challenge: string; redirect: string }>();
	const tokens = new Set<string>();
	const s = createServer((req, res) => {
		const origin = `http://${req.headers.host}`;
		const url = new URL(req.url ?? '/', origin);
		const json = (status: number, v: unknown) => {
			res.statusCode = status;
			res.setHeader('Content-Type', 'application/json');
			res.end(JSON.stringify(v));
		};
		const form = (then: (f: URLSearchParams) => void) => {
			let body = '';
			req.on('data', (d) => (body += d));
			req.on('end', () => then(new URLSearchParams(body)));
		};
		switch (url.pathname) {
			case '/__log':
				return json(200, log);
			case '/__no-dcr':
				dcr = false;
				return json(200, {});
			case '/mcp': {
				const token = req.headers.authorization?.replace(/^Bearer /, '') ?? '';
				if (!tokens.has(token)) {
					res.statusCode = 401;
					res.setHeader('WWW-Authenticate', `Bearer resource_metadata="${origin}/.well-known/oauth-protected-resource/mcp"`);
					res.end('unauthorized');
					return;
				}
				if (req.method !== 'POST') {
					res.statusCode = 405;
					res.end();
					return;
				}
				return answerMCP(req, res);
			}
			case '/.well-known/oauth-protected-resource/mcp':
				return json(200, { resource: origin + '/mcp', authorization_servers: [origin] });
			case '/.well-known/oauth-authorization-server':
				return json(200, {
					issuer: origin,
					authorization_endpoint: origin + '/authorize',
					token_endpoint: origin + '/token',
					response_types_supported: ['code'],
					code_challenge_methods_supported: ['S256'],
					...(dcr ? { registration_endpoint: origin + '/register' } : {})
				});
			case '/register':
				if (!dcr || req.method !== 'POST') return json(404, {});
				log.push('register');
				return json(201, { client_id: 'dcr-client' });
			case '/authorize': {
				const p = url.searchParams;
				const client = p.get('client_id') ?? '';
				if (!['dcr-client', 'manual-client'].includes(client) || p.get('code_challenge_method') !== 'S256') return json(400, { error: 'invalid_request' });
				const code = 'code-' + randomBytes(8).toString('hex');
				codes.set(code, { client, challenge: p.get('code_challenge') ?? '', redirect: p.get('redirect_uri') ?? '' });
				log.push(`authorize ${client} ${p.get('redirect_uri')} ${p.get('resource')}`);
				const back = new URL(p.get('redirect_uri') ?? '');
				back.searchParams.set('code', code);
				back.searchParams.set('state', p.get('state') ?? '');
				res.statusCode = 302;
				res.setHeader('Location', back.toString());
				res.end();
				return;
			}
			case '/token':
				return form((f) => {
					const basic = Buffer.from((req.headers.authorization ?? '').replace(/^Basic /, ''), 'base64').toString().split(':');
					const client = f.get('client_id') ?? decodeURIComponent(basic[0] ?? '');
					const secret = f.get('client_secret') ?? decodeURIComponent(basic[1] ?? '');
					const c = codes.get(f.get('code') ?? '');
					codes.delete(f.get('code') ?? '');
					const pkce = createHash('sha256').update(f.get('code_verifier') ?? '').digest('base64url');
					if (!c || c.client !== client || c.challenge !== pkce || c.redirect !== f.get('redirect_uri') || (client === 'manual-client' && secret !== 'manual-secret')) {
						log.push('token refused');
						return json(400, { error: 'invalid_grant' });
					}
					const token = 'tok-' + randomBytes(8).toString('hex');
					tokens.add(token);
					log.push('token ' + client);
					json(200, { access_token: token, token_type: 'Bearer', refresh_token: 'refresh-' + token, expires_in: 3600 });
				});
		}
		res.statusCode = 404;
		res.end();
	});
	return new Promise((ok) => s.listen(0, '127.0.0.1', () => ok(s)));
}

export type Start = {
	startedIn: string | undefined; // the folder mani starts from, inside mani.home, without --dir; undefined: --dir mani.home
	files: Record<string, string>; // files that exist before mani starts, by path inside mani.home
};

export const test = base.extend<{ mani: Mani } & Start>({
	startedIn: [undefined, { option: true }],
	files: [{}, { option: true }],
	mani: async ({ startedIn, files }, use) => {
		const root = resolve(import.meta.dirname, '../test-results/runtime');
		mkdirSync(root, { recursive: true });
		const home = mkdtempSync(join(root, 'mani-e2e-'));
		const cwd = startedIn === undefined ? undefined : join(home, startedIn);
		if (cwd) mkdirSync(cwd, { recursive: true });
		for (const [path, text] of Object.entries(files)) {
			mkdirSync(dirname(join(home, path)), { recursive: true });
			writeFileSync(join(home, path), text);
		}
		const ollama = await fakeOllama();
		const mcp = await fakeMCP();
		const oauth = await fakeOAuthMCP();
		// Port 0: the kernel picks a free port, so parallel workers never collide;
		// mani prints the address it got, and the link below carries it.
		const proc = spawn(BIN, ['web', '--no-open', '--addr', '127.0.0.1:0', ...(cwd ? [] : ['--dir', home])], {
			cwd,
			// DOCS_TOKEN out: the environment wins over Secrets, and the MCP tests set it as a Secret.
			// USERPROFILE is HOME on Windows: the real home is never touched.
			env: { ...process.env, DOCS_TOKEN: undefined, HOME: home, USERPROFILE: home, XDG_CONFIG_HOME: join(home, 'config'), XDG_DATA_HOME: join(home, 'data') }
		});
		const exited = new Promise((ok) => proc.once('exit', ok));
		const link = await new Promise<string>((ok, fail) => {
			let out = '';
			proc.stderr.on('data', (d) => {
				out += d;
				// Up to the newline, so a chunk split inside the token is not taken as the link.
				const m = out.match(/(http:\/\/\S+\?t=[0-9a-f]+)\n/);
				if (m) ok(m[1]);
			});
			proc.on('exit', (code) => fail(new Error(`mani web exited with ${code}:\n${out}`)));
		});
		await use({
			url: new URL(link).origin,
			link,
			ollama: `http://127.0.0.1:${(ollama.address() as AddressInfo).port}`,
			mcp: `http://127.0.0.1:${(mcp.address() as AddressInfo).port}/mcp`,
			oauth: `http://127.0.0.1:${(oauth.address() as AddressInfo).port}/mcp`,
			home
		});
		proc.kill();
		await exited; // Windows refuses to remove the folder of a running process
		ollama.close();
		mcp.close();
		oauth.close();
		rmSync(home, { recursive: true, force: true });
	}
});

export { expect } from '@playwright/test';

/** Signs in and adds the fake Ollama through the API, for tests about other pages. */
export async function signInWithOllama(page: import('@playwright/test').Page, mani: Mani) {
	await page.goto(mani.link);
	const status = await page.evaluate(
		(url) =>
			fetch('/api/providers/ollama', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ baseUrl: url }) }).then(
				(r) => r.status
			),
		mani.ollama
	);
	if (status !== 200) throw new Error(`adding the fake Ollama answered ${status}`);
}
