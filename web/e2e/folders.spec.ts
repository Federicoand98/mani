import type { Page } from '@playwright/test';
import { existsSync, mkdirSync, readdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, signInWithOllama, test } from './fixtures.ts';

const agentYaml = (name: string, more = '') => `identity:
  name: ${name}
  provider: ollama
  model: qwen3.5:9b
  prompt: "help"
context:
  inject: false
${more}`;
const TICKER = agentYaml('ticker', 'run:\n  triggers:\n    - { name: hourly, type: every, every: "1h", prompt: "say hi" }\n');

// mani starts from <home>/project without --dir, so it opens Home: <home>/mani.
test.use({ startedIn: 'project' });

function seed(dir: string, name: string, yaml = agentYaml(name)) {
	mkdirSync(join(dir, 'agents'), { recursive: true });
	writeFileSync(join(dir, 'agents', name + '.yaml'), yaml);
	return dir;
}

const active = (page: Page, name: string) => page.getByRole('button', { name: `Active folder: ${name}`, exact: true });
const notice = (page: Page, path: string) => page.getByRole('status').filter({ hasText: path });

// choose opens the menu of the folders and picks an item: its dialog is on screen.
async function choose(page: Page, item: string | RegExp, title: string) {
	await page.getByRole('button', { name: /^Active folder: / }).click();
	await page.getByRole('menu').getByRole('menuitem', { name: item }).click();
	const dialog = page.getByRole('dialog', { name: title, exact: true });
	await expect(dialog).toBeVisible();
	return dialog;
}

const confirm = (dialog: ReturnType<Page['getByRole']>) => dialog.getByRole('button', { name: 'Open', exact: true }).click();

test('the first run opens Home, created with agents/, and a new agent lands there', async ({ page, mani }) => {
	await signInWithOllama(page, mani);
	await expect(active(page, 'Home')).toHaveText('Home');
	const home = join(mani.home, 'mani');
	expect(readdirSync(join(home, 'agents'))).toEqual([]);
	await expect(page.getByRole('button', { name: 'Open that folder' })).toHaveCount(0);

	await page.goto(mani.url + '/agents/new');
	await page.getByRole('button', { name: /Plain agent/ }).click();
	await page.locator('#f-name').fill('first');
	await page.getByRole('button', { name: 'Create agent', exact: true }).click();
	await expect(page.getByRole('heading', { name: 'Your agent is saved' })).toBeVisible();
	expect(readdirSync(join(home, 'agents'))).toEqual(['first.yaml']);
	expect(readdirSync(join(mani.home, 'project'))).toEqual([]);
});

test('open another folder by its path, and come back from the menu', async ({ page, mani }) => {
	seed(join(mani.home, 'mani'), 'homebody');
	const other = seed(join(mani.home, 'other'), 'clerk');
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/agents');
	await expect(page.locator('a[title="agents/homebody.yaml"]')).toBeVisible();

	let dialog = await choose(page, 'Open folder…', 'Open a folder');
	await dialog.getByLabel('Folder', { exact: true }).fill(join(mani.home, 'missing'));
	await confirm(dialog);
	await expect(dialog.getByRole('alert')).toBeVisible();
	await dialog.getByRole('button', { name: 'Cancel' }).click();
	await expect(dialog).toBeHidden();
	await expect(active(page, 'Home')).toBeVisible();

	dialog = await choose(page, 'Open folder…', 'Open a folder');
	await dialog.getByLabel('Folder', { exact: true }).fill(other);
	await confirm(dialog);
	await expect(active(page, 'other')).toHaveText('other');
	await expect(page).toHaveURL(mani.url + '/');
	await page.goto(mani.url + '/agents');
	await expect(page.locator('a[title="agents/clerk.yaml"]')).toBeVisible();
	await expect(page.locator('a[title="agents/homebody.yaml"]')).toHaveCount(0);

	await confirm(await choose(page, 'Home', 'Open Home?'));
	await expect(active(page, 'Home')).toBeVisible();
	// The folder left is now one of the recent ones.
	await confirm(await choose(page, /^other/, 'Open other?'));
	await expect(active(page, 'other')).toBeVisible();
});

test('the scheduled agents of the folder left stop, and start again on return', async ({ page, mani }) => {
	const other = seed(join(mani.home, 'other'), 'clerk');
	await signInWithOllama(page, mani); // first, so the daemon starts with the fake Ollama
	seed(join(mani.home, 'mani'), 'ticker', TICKER);
	const row = page.getByRole('rowgroup', { name: 'ticker' }).getByRole('row').filter({ hasText: 'every 1h' });
	await page.goto(mani.url + '/schedules');
	await expect(row).toContainText(/in \d+m/, { timeout: 15000 });

	// Cancel stops nothing.
	let dialog = await choose(page, 'Open folder…', 'Open a folder');
	await expect(dialog).toContainText('1 scheduled agent stops here');
	await dialog.getByRole('button', { name: 'Cancel' }).click();
	await expect(row).toContainText(/in \d+m/);

	dialog = await choose(page, 'Open folder…', 'Open a folder');
	await dialog.getByLabel('Folder', { exact: true }).fill(other);
	await confirm(dialog);
	await expect(active(page, 'other')).toBeVisible();
	expect(readdirSync(join(mani.home, 'mani/agents/.mani/locks'))).toEqual([]);

	dialog = await choose(page, 'Home', 'Open Home?');
	await expect(dialog).not.toContainText('stops here');
	await confirm(dialog);
	await expect(active(page, 'Home')).toBeVisible();
	await page.goto(mani.url + '/schedules');
	await expect(row).toContainText(/in \d+m/, { timeout: 15000 });
});

test('a reply being written is announced before the switch, and its conversation is kept', async ({ page, mani }) => {
	const other = seed(join(mani.home, 'other'), 'clerk');
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/chat');
	await page.getByLabel('Write a message…').fill('slow please');
	await page.keyboard.press('Enter');
	await expect(page.getByText(/One two/)).toBeVisible();

	const dialog = await choose(page, 'Open folder…', 'Open a folder');
	await expect(dialog).toContainText('A reply is being written');
	await dialog.getByLabel('Folder', { exact: true }).fill(other);
	await confirm(dialog);
	await expect(active(page, 'other')).toBeVisible();

	await confirm(await choose(page, 'Home', 'Open Home?'));
	await expect(active(page, 'Home')).toBeVisible();
	await page.goto(mani.url + '/chat');
	await page.getByRole('complementary', { name: 'Conversations' }).getByRole('link', { name: /slow please/ }).click();
	await expect(page.getByRole('log').getByText('slow please')).toBeVisible();
});

test.describe('started from a folder with agents', () => {
	test.use({ files: { 'project/agents/helper.yaml': agentYaml('helper') } });

	test('the notice is on every page until dismissed, and nothing moves', async ({ page, mani }) => {
		const project = join(mani.home, 'project');
		await page.goto(mani.link);
		await expect(active(page, 'Home')).toBeVisible();
		await expect(notice(page, project)).toBeVisible();
		await page.goto(mani.url + '/settings');
		await notice(page, project).getByRole('button', { name: 'Dismiss' }).click();
		await expect(notice(page, project)).toHaveCount(0);

		const answered = page.waitForResponse('**/api/folders/active');
		await page.reload();
		await answered;
		await expect(active(page, 'Home')).toBeVisible();
		await expect(notice(page, project)).toHaveCount(0);
		expect(existsSync(join(project, 'agents/helper.yaml'))).toBe(true);
		expect(readdirSync(join(mani.home, 'mani/agents'))).toEqual([]);
	});

	test('Open that folder asks first, like the menu, then opens it', async ({ page, mani }) => {
		const project = join(mani.home, 'project');
		await page.goto(mani.link);
		await notice(page, project).getByRole('button', { name: 'Open that folder' }).click();
		await confirm(page.getByRole('dialog', { name: 'Open project?', exact: true }));
		await expect(active(page, 'project')).toBeVisible();
		await expect(notice(page, project)).toHaveCount(0);
		await page.goto(mani.url + '/agents');
		await expect(page.locator('a[title="agents/helper.yaml"]')).toBeVisible();
	});
});
