import { readFileSync, writeFileSync, existsSync, mkdirSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test } from './fixtures.ts';

const AGENT = `# Reviews pull requests. This comment must survive every save.
identity:
  name: reviewer      # kept short on purpose
  provider: ollama
  model: qwen3.5:9b
  prompt: "Review the diff."
capabilities:
  tools: [read, bash]
policy:
  tools:
    read: allow
`;

function seed(dir: string, rel = 'agents/reviewer.yaml', body = AGENT) {
	const p = join(dir, rel);
	mkdirSync(join(p, '..'), { recursive: true });
	writeFileSync(p, body);
	return p;
}

test('change a permission in the form: only that line changes on disk', async ({ page, mani }) => {
	const file = seed(mani.home);
	await page.goto(mani.link);
	await page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name: 'Agents' }).click();
	await page.getByRole('link', { name: 'reviewer', exact: true }).click();
	await expect(page.getByRole('heading', { name: 'reviewer', level: 1 })).toBeVisible();
	await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeDisabled();

	await page.getByRole('tab', { name: 'Policy', exact: true }).click();
	await page.getByRole('group', { name: 'Access for bash', exact: true }).getByRole('button', { name: 'Deny', exact: true }).click();
	await expect(page.getByText('Unsaved changes')).toBeVisible();
	await page.getByRole('button', { name: 'Save', exact: true }).click();
	await expect(page.getByText('Saved', { exact: true })).toBeVisible();

	const disk = readFileSync(file, 'utf8');
	expect(disk).toBe(AGENT.replace('    read: allow\n', '    read: allow\n    bash: deny\n'));
});

test('a problem is listed and Fix leads to its field', async ({ page, mani }) => {
	seed(mani.home);
	await page.goto(mani.link);
	await page.goto(mani.url + '/agents/agents/reviewer.yaml');
	await page.getByRole('button', { name: 'Advanced options' }).click();
	await page.getByRole('tab', { name: 'Limits', exact: true }).click();
	await page.getByLabel('Run timeout').fill('2 minutes');
	await expect(page.getByText(/limits\.max_duration/)).toBeVisible();
	// Saving a file with problems is allowed, as before.
	await expect(page.getByRole('button', { name: 'Save', exact: true })).toBeEnabled();

	await page.getByRole('button', { name: 'Agent settings' }).click();
	await expect(page.getByRole('tab', { name: 'Agent', exact: true })).toHaveAttribute('aria-selected', 'true');
	await page.getByRole('button', { name: 'Fix', exact: true }).click();
	await expect(page.getByRole('tab', { name: 'Limits', exact: true })).toHaveAttribute('aria-selected', 'true');
	await expect(page.getByLabel('Run timeout')).toBeVisible();
});

test('a subagent can be another agent file, and a wrong path is a problem on its line', async ({ page, mani }) => {
	seed(mani.home);
	const lead = `identity:
  name: lead
  provider: ollama
  model: qwen3.5:9b
capabilities:
  tools: [delegate]
  subagents:
    - agent: ./missing.yaml
`;
	const file = seed(mani.home, 'agents/lead.yaml', lead);
	await page.goto(mani.link);
	await page.goto(mani.url + '/agents/agents/lead.yaml?block=capabilities.subagents');
	await page.getByRole('tab', { name: 'Tools', exact: true }).click();
	await page.getByRole('tab', { name: 'Subagents', exact: true }).click();
	await expect(page.getByText(/missing\.yaml.*file not found/).first()).toBeVisible();
	const entry = page.locator('[data-path="capabilities.subagents[0]"]');
	await expect(entry.getByLabel('Agent file')).toBeVisible();
	await expect(entry.getByLabel('Instructions')).toHaveCount(0);

	await entry.getByLabel('Agent file').fill('./reviewer.yaml');
	// The reviewer has no description of its own: the entry must say what it is for.
	await expect(page.getByText(/"reviewer": description required/).first()).toBeVisible();
	await entry.getByLabel('Description').fill('Reviews a diff');
	await expect(page.getByText(/description required/)).toHaveCount(0);
	await page.getByRole('button', { name: 'Save', exact: true }).click();
	await expect(page.getByText('Saved', { exact: true })).toBeVisible();
	expect(readFileSync(file, 'utf8')).toBe(
		lead.replace('./missing.yaml\n', './reviewer.yaml\n      description: Reviews a diff\n')
	);
});

test('the form and the YAML tab show the same file', async ({ page, mani }) => {
	seed(mani.home);
	await page.goto(mani.link);
	await page.goto(mani.url + '/agents/agents/reviewer.yaml');
	await page.locator('#f-name').fill('critic');

	await page.getByRole('tab', { name: 'YAML', exact: true }).click();
	const yaml = page.locator('.cm-content');
	await expect(yaml).toContainText('name: critic      # kept short on purpose');

	await yaml.click();
	await page.keyboard.press('ControlOrMeta+End');
	await page.keyboard.type('limits:\n  max_tool_calls: 7\n');
	await page.getByRole('button', { name: 'Advanced options' }).click();
	await page.getByRole('tab', { name: 'Limits', exact: true }).click();
	await expect(page.getByLabel('Tool calls per run')).toHaveValue('7');
});

test('a change on disk: reloads when clean, warns and refuses a stale save when not', async ({ page, mani }) => {
	const file = seed(mani.home);
	await page.goto(mani.link);
	await page.goto(mani.url + '/agents/agents/reviewer.yaml');
	await expect(page.locator('#f-name')).toHaveValue('reviewer');

	writeFileSync(file, AGENT.replace('Review the diff.', 'Review it twice.'));
	await expect(page.locator('#f-prompt')).toHaveValue('Review it twice.', { timeout: 8000 });

	await page.locator('#f-desc').fill('local edit');
	writeFileSync(file, AGENT.replace('Review the diff.', 'Someone else.'));
	await expect(page.getByText('This file changed on disk.')).toBeVisible({ timeout: 8000 });
	await page.getByRole('button', { name: 'Save', exact: true }).click();
	await expect(page.getByText(/Not saved: the file changed on disk/)).toBeVisible();
	await expect(page.getByRole('button', { name: 'Reload, drop my changes' })).toBeVisible();
	await page.getByRole('button', { name: 'Overwrite with mine' }).click();
	await expect(page.getByText('Saved', { exact: true })).toBeVisible();
	expect(readFileSync(file, 'utf8')).toContain('description: local edit');
});

test('?block=run opens Advanced options on the Run tab, with no File tab', async ({ page, mani }) => {
	seed(mani.home);
	await page.goto(mani.link);
	await page.goto(mani.url + '/agents/agents/reviewer.yaml?block=run');
	await expect(page.getByRole('tablist', { name: 'Advanced options' })).toBeVisible();
	await expect(page.getByRole('tab', { name: 'Run', exact: true })).toHaveAttribute('aria-selected', 'true');
	await expect(page.getByRole('tab', { name: 'File', exact: true })).toHaveCount(0);
});

test('duplicate, edit and delete from the list', async ({ page, mani }) => {
	seed(mani.home);
	await page.goto(mani.link);
	await page.goto(mani.url + '/agents');

	// A row by the file it shows: names alone overlap (reviewer, reviewer-strict).
	const row = (name: string) => page.getByRole('row').filter({ has: page.locator(`a[title="agents/${name}.yaml"]`) });
	await row('reviewer').getByRole('button', { name: 'Duplicate reviewer' }).click();
	await page.getByLabel('New name').fill('reviewer-strict');
	await row('reviewer').getByRole('button', { name: 'Duplicate', exact: true }).click();
	await expect(page.getByText('Created agents/reviewer-strict.yaml')).toBeVisible();
	const copy = readFileSync(join(mani.home, 'agents/reviewer-strict.yaml'), 'utf8');
	expect(copy).toBe(AGENT.replace('name: reviewer      #', 'name: reviewer-strict      #'));

	await row('reviewer-strict').getByRole('link', { name: 'Edit reviewer-strict' }).click();
	await expect(page).toHaveURL(/\/agents\/agents\/reviewer-strict\.yaml$/);
	await page.goBack();

	await row('reviewer-strict').getByRole('button', { name: 'Delete reviewer-strict' }).click();
	await row('reviewer-strict').getByRole('button', { name: 'Delete', exact: true }).last().click();
	await expect(page.getByText('agents/reviewer-strict.yaml deleted')).toBeVisible();
	expect(existsSync(join(mani.home, 'agents/reviewer-strict.yaml'))).toBe(false);
});
