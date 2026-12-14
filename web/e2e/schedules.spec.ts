import { mkdirSync, writeFileSync } from 'node:fs';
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
