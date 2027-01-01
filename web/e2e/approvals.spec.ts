import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, signInWithOllama, test, type Mani } from './fixtures.ts';

// An agent whose bash is set to "Ask": its "run it" task makes the fake Ollama call bash.
const helper = (timeout: string) => `identity:
  name: helper
  provider: ollama
  model: qwen3.5:9b
  prompt: "help"
capabilities:
  tools: [bash]
context:
  inject: false
policy:
  tools:
    bash: ask
observability:
  journal:
    enabled: true
    path: runs/helper
run:
  approval_timeout: ${timeout}
  triggers:
    - { name: hourly, type: every, every: "1h", prompt: "run it" }
`;

const TICKER = `identity:
  name: ticker
  provider: ollama
  model: qwen3.5:9b
  prompt: "tick"
context:
  inject: false
observability:
  journal:
    enabled: true
    path: runs/ticker
run:
  triggers:
    - { name: often, type: every, every: "2s", prompt: "say hi" }
`;

// After signInWithOllama: a daemon built before the fake Ollama is added would call
// the default one, and Run now could land in it while it drains.
function seed(mani: Mani, file: string, yaml: string) {
	mkdirSync(join(mani.home, 'agents'), { recursive: true });
	writeFileSync(join(mani.home, 'agents', file), yaml);
}

const chats = async (mani: Mani) => ((await (await fetch(mani.ollama + '/__requests')).json()) as unknown[]).length;

/** Queues a task of the helper's trigger, once its daemon is up. */
async function runNow(page: import('@playwright/test').Page) {
	await expect
		.poll(() => page.evaluate(() => fetch('/api/schedules/agents%2Fhelper.yaml/hourly/run', { method: 'POST' }).then((r) => r.status)), {
			timeout: 15000
		})
		.toBe(202);
}

test('an every trigger starts runs on its own, and Pause stops them', async ({ page, mani }) => {
	await signInWithOllama(page, mani);
	seed(mani, 'ticker.yaml', TICKER);
	await page.goto(mani.url + '/schedules');
	const card = page.getByRole('rowgroup', { name: 'ticker' });
	await expect(card.getByRole('button', { name: /^Run now/ }).first()).toBeEnabled({ timeout: 15000 });
	// Nobody pressed Run now: the run comes from the trigger.
	await expect(card.getByRole('link', { name: /Last run/ })).toBeVisible({ timeout: 15000 });

	await card.getByRole('button', { name: 'Pause' }).click();
	await expect(card.getByText('Paused', { exact: true }).first()).toBeVisible();
	await page.waitForTimeout(1000); // a task already running finishes (drain)
	const before = await chats(mani);
	await page.waitForTimeout(5000); // more than two intervals
	expect(await chats(mani)).toBe(before);
});

test('an "ask" waits in Approvals, Allow lets the run finish', async ({ page, mani }) => {
	await signInWithOllama(page, mani);
	seed(mani, 'helper.yaml', helper('1h'));
	await runNow(page);

	// Home and the sidebar say that something is waiting.
	await page.goto(mani.url + '/');
	await expect(page.getByRole('heading', { name: 'Waiting for you' })).toBeVisible({ timeout: 15000 });
	await expect(page).toHaveTitle(/^\(1\) /);
	await expect(page.getByRole('link', { name: /Approvals.*1 waiting/ })).toBeVisible();

	await page.getByRole('link', { name: /Approvals.*1 waiting/ }).click();
	const ask = page.getByRole('region', { name: 'helper' });
	await expect(ask).toContainText('echo hello-from-bash');
	await expect(ask).toContainText('Answer within');
	const run = await ask.getByRole('link', { name: 'Open the run' }).getAttribute('href');
	await ask.getByRole('button', { name: 'Allow' }).click();
	await expect(page.getByText('Allowed bash.')).toBeVisible();
	await expect(page.getByText('Nothing is waiting for you')).toBeVisible();
	await expect(page).toHaveTitle(/^Approvals - mani$/);

	await page.goto(mani.url + run!);
	await expect(page.getByText('The tool said: hello-from-bash')).toBeVisible({ timeout: 15000 });
	await expect(page.locator('li.ev', { hasText: 'echo hello-from-bash' })).toContainText('Allowed once in Approvals');
});

test('an "ask" nobody answers expires, and the run is denied', async ({ page, mani }) => {
	test.setTimeout(60_000); // daemon start, approval_timeout and polling add up to ~20 s
	await signInWithOllama(page, mani);
	seed(mani, 'helper.yaml', helper('10s'));
	await runNow(page);

	await page.goto(mani.url + '/approvals');
	const ask = page.getByRole('region', { name: 'helper' });
	await expect(ask).toContainText('echo hello-from-bash', { timeout: 15000 });
	const run = await ask.getByRole('link', { name: 'Open the run' }).getAttribute('href');
	// The countdown reaches Expired, then the request leaves the list.
	await expect(ask.getByText('Expired')).toBeVisible({ timeout: 15000 });
	await expect(ask.getByRole('button', { name: 'Allow' })).toBeDisabled();
	await expect(page.getByText('Nothing is waiting for you')).toBeVisible({ timeout: 10000 });

	await page.goto(mani.url + run!);
	await expect(page.locator('li.ev', { hasText: 'echo hello-from-bash' })).toContainText('Denied: nobody answered in time', { timeout: 15000 });
});
