import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, signInWithOllama, test } from './fixtures.ts';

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
    - { name: hourly, type: every, every: "1h", prompt: "say hi" }
`;

test('Schedules shows a trigger, pauses and resumes it, and Run now starts a run', async ({ page, mani }) => {
	await signInWithOllama(page, mani); // first, so the daemon starts with the fake Ollama
	mkdirSync(join(mani.home, 'agents'), { recursive: true });
	writeFileSync(join(mani.home, 'agents/ticker.yaml'), TICKER);
	await page.goto(mani.url + '/schedules');
	await expect(page).toHaveTitle(/^Schedules - mani$/);

	const card = page.getByRole('rowgroup', { name: 'ticker' });
	// The daemon host scans every 2 s and the page polls every 3 s.
	const row = card.getByRole('row').filter({ hasText: 'every 1h' });
	await expect(row).toContainText(/in \d+m/, { timeout: 15000 });
	await expect(row).toContainText('say hi');
	await expect(page.getByText(/In memory|Durable queue/)).toHaveCount(0);

	await card.getByRole('button', { name: 'Pause' }).click();
	await expect(card.getByText('Paused', { exact: true }).first()).toBeVisible();
	await expect(row).toHaveClass(/paused/);
	await expect(row.getByRole('button', { name: 'Run now: every 1h' })).toBeDisabled();

	await card.getByRole('button', { name: 'Resume' }).click();
	await expect(row).not.toHaveClass(/paused/);
	await row.getByRole('button', { name: 'Run now: every 1h' }).click();

	// The run of the manual task becomes the agent's last run, linked to its detail.
	const last = card.getByRole('link', { name: /Last run/ });
	await expect(last).toBeVisible({ timeout: 15000 });
	await last.click();
	await expect(page).toHaveURL(/\/runs\/[^/]+$/);
});

test('Schedules adds and deletes a trigger, the YAML keeps its comments, Pause greys every row', async ({ page, mani }) => {
	await signInWithOllama(page, mani);
	mkdirSync(join(mani.home, 'agents'), { recursive: true });
	const file = join(mani.home, 'agents/ticker.yaml');
	writeFileSync(file, TICKER.replace('run:\n', '# keep me\nrun:\n  # the schedule\n'));
	await page.goto(mani.url + '/schedules');

	const card = page.getByRole('rowgroup', { name: 'ticker' });
	await expect(card.getByRole('row').filter({ hasText: 'every 1h' })).toBeVisible({ timeout: 15000 });

	await page.getByRole('button', { name: 'New schedule' }).first().click();
	const dialog = page.getByRole('dialog');
	await dialog.getByRole('button', { name: 'Daily' }).click();
	await dialog.getByLabel('At').fill('07:00');
	await dialog.getByLabel('Task').fill('morning digest');
	await dialog.getByRole('button', { name: 'Add schedule' }).click();
	await expect(dialog).toHaveCount(0);

	const daily = card.getByRole('row').filter({ hasText: 'daily 07:00' });
	await expect(daily).toContainText('morning digest', { timeout: 15000 });
	let yaml = readFileSync(file, 'utf8');
	expect(yaml).toContain('# keep me');
	expect(yaml).toContain('# the schedule');
	expect(yaml).toContain('morning digest');

	// Pause is per agent: both of its rows grey out.
	await card.getByRole('button', { name: 'Pause' }).click();
	await expect(card.getByRole('row').filter({ hasText: /every 1h|daily 07:00/ })).toHaveCount(2);
	for (const row of await card.getByRole('row').filter({ hasText: /every 1h|daily 07:00/ }).all()) {
		await expect(row).toHaveClass(/paused/);
	}
	await card.getByRole('button', { name: 'Resume' }).click();
	await expect(daily).not.toHaveClass(/paused/);

	await card.getByRole('button', { name: 'Delete every 1h' }).click();
	await expect(card).toContainText('Delete every 1h? It is removed from ticker.yaml.');
	await card.getByRole('button', { name: 'Delete', exact: true }).click();
	await expect(card.getByRole('row').filter({ hasText: 'every 1h' })).toHaveCount(0);
	await expect(daily).toBeVisible();
	yaml = readFileSync(file, 'utf8');
	expect(yaml).not.toContain('say hi');
	expect(yaml).toContain('# keep me');
	expect(yaml).toContain('# the schedule');
	expect(yaml).toContain('morning digest');
});
