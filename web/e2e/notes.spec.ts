import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import type { Page } from '@playwright/test';
import { expect, signInWithOllama, test, type Mani } from './fixtures.ts';

const PLAIN = `# The night watch. This comment must survive.
identity:
  name: watch      # short on purpose
  provider: ollama
  model: qwen3.5:9b
  prompt: "Watch the disk."
context:
  inject: false    # no AGENTS.md
`;
const NOTES = '  notes:\n    enabled: true\n    path: notes/watch\n';

const index = (mani: Mani) => join(mani.home, 'notes/watch/NOTES.md');

/** Says text in a new conversation with the agent and returns the system message the model got. */
async function say(page: Page, mani: Mani, text: string, reply: RegExp) {
	await page.goto(mani.url + '/chat?agent=agents%2Fwatch.yaml');
	await page.getByLabel('Write a message…').fill(text);
	await page.keyboard.press('Enter');
	await expect(page.getByText(reply)).toBeVisible();
	await expect(page.getByRole('button', { name: 'Stop', exact: true })).toBeHidden();
	const { messages } = (await (await fetch(mani.ollama + '/__last')).json()) as { messages: { role: string; content: string }[] };
	return messages.filter((m) => m.role === 'system').map((m) => m.content).join('\n');
}

async function openIndex(page: Page, mani: Mani) {
	await page.goto(mani.url + '/agents/agents/watch.yaml');
	await page.getByRole('tab', { name: 'Notes', exact: true }).click();
	await page.getByRole('button', { name: /^NOTES\.md/ }).click();
	return page.getByLabel('Note text');
}

test.describe('with notes on', () => {
	test.use({ files: { 'agents/watch.yaml': PLAIN + NOTES } });

	test('the next conversation finds the notes of the last one, and the correction made in the console', async ({ page, mani }) => {
		await signInWithOllama(page, mani);
		await say(page, mani, 'note NOTES.md: disk full on monday', /The tool said: Wrote NOTES\.md/);
		expect(readFileSync(index(mani), 'utf8')).toBe('disk full on monday');
		expect(await say(page, mani, 'hello', /Hello there, friend/)).toContain('disk full on monday');

		const text = await openIndex(page, mani);
		await expect(text).toHaveValue('disk full on monday');
		await text.fill('disk replaced on tuesday');
		await page.getByRole('button', { name: 'Save note' }).click();
		await expect.poll(() => readFileSync(index(mani), 'utf8')).toBe('disk replaced on tuesday');

		const system = await say(page, mani, 'hello', /Hello there, friend/);
		expect(system).toContain('disk replaced on tuesday');
		expect(system).not.toContain('disk full on monday');
	});

	test('a note the agent changed meanwhile is overwritten only on request', async ({ page, mani }) => {
		await signInWithOllama(page, mani);
		await say(page, mani, 'note NOTES.md: first', /The tool said: Wrote NOTES\.md/);
		const text = await openIndex(page, mani);
		await expect(text).toHaveValue('first');

		const other = await page.context().newPage();
		await say(other, mani, 'note NOTES.md: second', /The tool said: Wrote NOTES\.md/);
		await other.close();
		await text.fill('mine');
		await page.getByRole('button', { name: 'Save note' }).click();
		const overwrite = page.getByRole('alert').getByRole('button', { name: 'Overwrite with mine' });
		await expect(overwrite).toBeVisible();
		expect(readFileSync(index(mani), 'utf8')).toBe('second');
		await overwrite.click();
		await expect.poll(() => readFileSync(index(mani), 'utf8')).toBe('mine');
		await expect(overwrite).toBeHidden();
	});
});

test('an agent made from a template or imported gets its notes folder written, under its own name', async ({ page, mani }) => {
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/agents/new');
	await page.getByRole('button', { name: /Daily monitor/ }).click();
	await page.locator('#f-name').fill('disks');
	await page.getByRole('button', { name: 'Create agent', exact: true }).click();
	await expect(page.getByRole('heading', { name: 'Your agent is saved' })).toBeVisible();
	expect(readFileSync(join(mani.home, 'agents/disks.yaml'), 'utf8')).toMatch(/\n    path: notes\/disks\r?\n/);

	await page.goto(mani.url + '/agents/new');
	await page.getByRole('button', { name: /Import YAML/ }).click();
	await page.getByLabel('Or paste it').fill(PLAIN + '  notes:\n    enabled: true\n');
	await page.getByRole('button', { name: 'Save and open' }).click();
	await expect(page.getByRole('heading', { name: 'watch', level: 1 })).toBeVisible();
	expect(readFileSync(join(mani.home, 'agents/watch.yaml'), 'utf8')).toBe(PLAIN + NOTES);
});

test.describe('with notes never turned on', () => {
	test.use({ files: { 'agents/watch.yaml': PLAIN } });

	test('turning them on in Context writes only their lines, with the folder', async ({ page, mani }) => {
		await signInWithOllama(page, mani);
		await page.goto(mani.url + '/agents/agents/watch.yaml');
		await page.getByRole('tab', { name: 'Context', exact: true }).click();
		await page.getByLabel('Keep notes between runs').check();
		await expect(page.getByLabel('Notes folder')).toHaveValue('notes/watch');
		await page.getByRole('button', { name: 'Save', exact: true }).click();
		await expect(page.getByText('Saved', { exact: true })).toBeVisible();
		expect(readFileSync(join(mani.home, 'agents/watch.yaml'), 'utf8')).toBe(PLAIN + NOTES);

		await page.getByRole('tab', { name: 'Notes', exact: true }).click();
		await expect(page.getByRole('heading', { name: 'No notes yet' })).toBeVisible();
		expect(existsSync(join(mani.home, 'notes'))).toBe(false);
	});
});
