import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, signInWithOllama, test, type Mani } from './fixtures.ts';

// An agent with the fake MCP server that wants OAuth, run by an hourly trigger.
// The 1h backoff keeps the daemon from retrying on its own: only the sign-in restarts it.
const docs = (mani: Mani) => `identity:
  name: docs
  provider: ollama
  model: qwen3.5:9b
  prompt: "help"
context:
  inject: false
capabilities:
  mcp:
    - name: docs
      url: ${mani.oauth}
run:
  scheduler:
    retry: { backoff: 1h }
  triggers:
    - { name: hourly, type: every, every: "1h", prompt: "say hi" }
`;

function seed(mani: Mani) {
	mkdirSync(join(mani.home, 'agents'), { recursive: true });
	writeFileSync(join(mani.home, 'agents/docs.yaml'), docs(mani));
}

const log = (mani: Mani) => fetch(new URL('/__log', mani.oauth)).then((r) => r.json() as Promise<string[]>);
const credential = (mani: Mani) => JSON.parse(readFileSync(join(mani.home, 'data/mani/auth.json'), 'utf8')).mcp?.[mani.oauth];
const host = (mani: Mani) => new URL(mani.oauth).host;

test('an agent that needs sign-in: Home sends you to Connect, and the schedule starts with the token', async ({ page, mani }) => {
	seed(mani);
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/');

	// The daemon host scans every 2 s and Home polls the schedules every 3 s.
	const step = page.locator('section.waiting a.step', { hasText: 'docs needs sign-in' });
	await expect(step).toBeVisible({ timeout: 15000 });
	await step.click();
	await expect(page).toHaveURL(/\/agents\/agents\/docs\.yaml\?block=capabilities\.mcp$/);

	// Opened from the sign-in link, the workbench tests the server by itself.
	const server = page.locator('#setup-tools-mcp .entry');
	const popup = page.context().waitForEvent('page');
	await server.getByRole('button', { name: 'Connect', exact: true }).click();
	const signIn = await popup;
	await expect(signIn.getByText('Signed in to ' + host(mani))).toBeVisible();

	await expect(server.getByRole('status')).toHaveText('Connected over streamable');
	await expect(server.locator('.tool-row')).toHaveText([/search\s*Search the docs/, /fetch_page\s*Fetch one docs page/]);
	const redirect = mani.url + '/oauth/callback';
	expect(await log(mani)).toEqual(['register', `authorize dcr-client ${redirect} ${mani.oauth}`, 'token dcr-client']);
	const cred = credential(mani);
	expect(cred).toMatchObject({ type: 'oauth', client_id: 'dcr-client' });
	expect(cred.access).toMatch(/^tok-/);
	expect(cred.refresh).toBe('refresh-' + cred.access);

	// The sign-in restarts the daemon at once, without waiting for its backoff.
	await expect
		.poll(() => page.evaluate(() => fetch('/api/schedules').then((r) => r.json()).then((b) => b.schedules)), { timeout: 15000 })
		.toEqual(expect.arrayContaining([expect.objectContaining({ agent: 'docs', state: 'active' })]));
	await page.goto(mani.url + '/');
	await expect(page.getByRole('heading', { name: 'Next starts' })).toBeVisible();
	await expect(page.getByText('docs needs sign-in')).toHaveCount(0);
});

test('a server without registration: the console asks for the client and signs in with it', async ({ page, mani }) => {
	await fetch(new URL('/__no-dcr', mani.oauth), { method: 'POST' });
	seed(mani);
	await page.goto(mani.link);
	await page.goto(mani.url + '/agents/agents/docs.yaml?block=capabilities.mcp');

	const server = page.locator('#setup-tools-mcp .entry');
	await server.getByRole('button', { name: 'Connect', exact: true }).click();
	const connect = server.locator('[data-connect="docs"]');
	await expect(connect).toContainText('This server has no automatic registration');
	await connect.getByLabel('Client ID').fill('manual-client');
	await connect.getByLabel('Client secret').fill('manual-secret');
	const popup = page.context().waitForEvent('page');
	await connect.getByRole('button', { name: 'Connect', exact: true }).click();
	await expect((await popup).getByText('Signed in to ' + host(mani))).toBeVisible();

	await expect(server.getByRole('status')).toHaveText('Connected over streamable');
	expect(await log(mani)).toEqual([`authorize manual-client ${mani.url}/oauth/callback ${mani.oauth}`, 'token manual-client']);
	expect(credential(mani)).toMatchObject({ type: 'oauth', client_id: 'manual-client', client_secret: 'manual-secret' });
	// The secret stays out of the manifest.
	expect(readFileSync(join(mani.home, 'agents/docs.yaml'), 'utf8')).not.toContain('manual');
});
