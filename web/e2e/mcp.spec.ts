import { mkdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, signInWithOllama, test, type Mani } from './fixtures.ts';

// An agent with the fake remote MCP server; the token comes from ${DOCS_TOKEN}.
const docs = (mani: Mani, auth = 'Bearer ${DOCS_TOKEN}') => `identity:
  name: docs
  provider: ollama
  model: qwen3.5:9b
  prompt: "help"
context:
  inject: false
capabilities:
  mcp:
    - name: docs
      url: ${mani.mcp}
      headers:
        Authorization: "${auth}"
policy:
  tools:
    search: allow
`;

function seed(mani: Mani, body: string) {
	mkdirSync(join(mani.home, 'agents'), { recursive: true });
	const p = join(mani.home, 'agents/docs.yaml');
	writeFileSync(p, body);
	return p;
}

const auth = (mani: Mani) => fetch(new URL('/__auth', mani.mcp)).then((r) => r.json() as Promise<string[]>);

async function setSecret(page: import('@playwright/test').Page, name: string, value: string) {
	const status = await page.evaluate(
		([n, v]) => fetch('/api/secrets/' + n, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ value: v }) }).then((r) => r.status),
		[name, value]
	);
	expect(status).toBeLessThan(300);
}

test('a remote server in the workbench: set its secret, test it, pick its tools', async ({ page, mani }) => {
	const file = seed(mani, docs(mani));
	await page.goto(mani.link);
	await page.goto(mani.url + '/agents/agents/docs.yaml');
	await page.getByRole('tab', { name: 'Tools', exact: true }).click();
	await page.getByRole('tab', { name: 'MCP', exact: true }).click();
	const server = page.locator('#setup-tools-mcp .entry');
	await expect(server.getByRole('group', { name: 'Server location' }).getByRole('button', { name: 'Remote' })).toHaveAttribute('aria-pressed', 'true');

	const secret = server.locator('[data-secret="DOCS_TOKEN"]');
	await expect(secret).toContainText('No Secret with this name');
	await secret.getByRole('button', { name: 'Set secret' }).click();
	await secret.getByLabel('Value of secret DOCS_TOKEN').fill('s3cret');
	await secret.getByRole('button', { name: 'Save', exact: true }).click();
	await expect(secret).toContainText('Secret set');
	const stored = join(mani.home, 'data/mani/auth.json');
	expect(JSON.parse(readFileSync(stored, 'utf8')).secrets).toEqual({ DOCS_TOKEN: 's3cret' });
	if (process.platform !== 'win32') expect(statSync(stored).mode & 0o777).toBe(0o600);

	await server.getByRole('button', { name: 'Test connection' }).click();
	await expect(server.getByRole('status')).toHaveText('Connected over streamable');
	await expect(server.locator('.tool-row')).toHaveText([/search\s*Search the docs/, /fetch_page\s*Fetch one docs page/]);
	expect(await auth(mani)).toContain('Bearer s3cret');

	await server.locator('[data-mcp-tool="fetch_page"]').uncheck();
	// The last tool left cannot be unchecked: an empty tools: would mean all of them.
	await expect(server.locator('[data-mcp-tool="search"]')).toBeDisabled();
	await page.getByRole('button', { name: 'Save', exact: true }).click();
	await expect(page.getByText('Saved', { exact: true })).toBeVisible();
	const disk = readFileSync(file, 'utf8');
	expect(disk).toMatch(/tools:\s*(\[search\]|\n\s*- search\n)/);
	expect(disk).not.toContain('fetch_page');
	expect(disk).not.toContain('s3cret');
});

test('an agent calls a tool of a remote server in the chat', async ({ page, mani }) => {
	seed(mani, docs(mani));
	await signInWithOllama(page, mani);
	await setSecret(page, 'DOCS_TOKEN', 's3cret');
	await page.goto(mani.url + '/chat?agent=agents%2Fdocs.yaml');

	await page.getByLabel('Write a message…').fill('please search docs');
	await page.keyboard.press('Enter');
	await expect(page.getByText('The tool said: found: mani')).toBeVisible();
	const call = page.locator('details.tool', { hasText: 'search' });
	await expect(call.getByText('Done')).toBeVisible();
	expect((await auth(mani)).every((h) => h === 'Bearer s3cret')).toBe(true);
});

test('a server that refuses the agent: the chat and the Agents list say why', async ({ page, mani }) => {
	seed(mani, docs(mani, 'Bearer wrong'));
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/chat?agent=agents%2Fdocs.yaml');

	await page.getByLabel('Write a message…').fill('hello');
	await page.keyboard.press('Enter');
	await expect(page.getByRole('alert').filter({ hasText: 'cannot start' })).toContainText('mcp "docs"');
	expect(await auth(mani)).toContain('Bearer wrong'); // the server was reached, and refused

	await page.goto(mani.url + '/agents');
	const row = page.getByRole('row').filter({ has: page.locator('a[title="agents/docs.yaml"]') });
	await expect(row.getByText('Cannot start', { exact: true })).toBeVisible();
	await expect(row.locator('.start-error')).toContainText('mcp "docs"');
});

test('Settings > Secrets: add, replace and remove a secret', async ({ page, mani }) => {
	await page.goto(mani.link);
	await page.goto(mani.url + '/settings');
	const section = page.locator('section', { has: page.getByRole('heading', { name: 'Secrets', exact: true }) });
	await expect(section.getByText('No secrets yet.')).toBeVisible();
	const stored = () => JSON.parse(readFileSync(join(mani.home, 'data/mani/auth.json'), 'utf8')).secrets ?? {};

	await section.getByRole('button', { name: '+ Add secret' }).click();
	await section.getByLabel('Name').fill('DOCS_TOKEN');
	await section.getByLabel('Value').fill('first');
	await section.getByRole('button', { name: 'Save', exact: true }).click();
	await expect(section.getByText('Secret DOCS_TOKEN saved.')).toBeVisible();
	await expect(section.locator('[data-secret="DOCS_TOKEN"]')).toBeVisible();
	expect(stored()).toEqual({ DOCS_TOKEN: 'first' });

	await section.getByRole('button', { name: 'Replace secret DOCS_TOKEN' }).click();
	await section.getByLabel('New value of DOCS_TOKEN').fill('second');
	await section.getByRole('button', { name: 'Save', exact: true }).click();
	await expect(section.getByText('Secret DOCS_TOKEN saved.')).toBeVisible();
	expect(stored()).toEqual({ DOCS_TOKEN: 'second' });

	await section.getByRole('button', { name: 'Remove secret DOCS_TOKEN' }).click();
	await section.getByRole('button', { name: 'Confirm removing secret DOCS_TOKEN' }).click();
	await expect(section.getByText('Secret DOCS_TOKEN removed.')).toBeVisible();
	await expect(section.getByText('No secrets yet.')).toBeVisible();
	expect(stored()).toEqual({});
});
