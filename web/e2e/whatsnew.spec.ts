import type { Page } from '@playwright/test';
import { expect, test } from './fixtures.ts';

// WHATSNEW.md is bundled at build time and has only "## Unreleased" until a
// release: the test adds release sections to the bundled text on the way to the
// browser, and gives /api/health the version under test (M8-21). This relies on
// the build emitting the ?raw text as a template literal with real newlines: if
// it ever becomes a quoted string, the replace stops matching and every test fails.
// The newline may be CRLF: that is how git checks the file out on Windows.
const RELEASES = '## 9.9.9\n\n- Notes of nine nine nine.\n\n## 9.9.8\n\n- Notes of nine nine eight.\n\n## 9.9.7\n\n- Notes of nine nine seven.\n\n';

async function release(page: Page, version: () => string) {
	await page.route('**/_app/immutable/**/*.js', async (route) => {
		const res = await route.fetch();
		const body = await res.text();
		await route.fulfill({ response: res, body: body.replace(/## Unreleased(\r|\\r)?\n/, (heading) => RELEASES + heading) });
	});
	await page.route('**/api/health', async (route) => {
		const res = await route.fetch();
		await route.fulfill({ response: res, json: { ...(await res.json()), version: version() } });
	});
}

const dialog = (page: Page) => page.getByRole('dialog', { name: "What's new" });
const seen = (page: Page) => page.evaluate(() => localStorage.getItem('mani.whatsnew.seen'));

test('the notes open on the first visit, not on the next, and reopen from the footer', async ({ page, mani }) => {
	await release(page, () => '9.9.8');
	await page.goto(mani.link);

	await expect(dialog(page).getByRole('heading', { name: '9.9.8' })).toBeVisible();
	await expect(dialog(page).getByText('Notes of nine nine eight.')).toBeVisible();
	await expect(dialog(page).getByText('Notes of nine nine nine.')).toBeHidden();
	await dialog(page).getByRole('button', { name: 'Got it' }).click();
	await expect(dialog(page)).toBeHidden();
	expect(await seen(page)).toBe('9.9.8');

	await page.reload();
	const footer = page.getByRole('button', { name: 'mani 9.9.8' });
	await expect(footer).toBeVisible();
	await expect(dialog(page)).toBeHidden();

	await footer.click();
	await expect(dialog(page).getByRole('heading', { level: 3 })).toHaveText(['9.9.8']);
	await expect(dialog(page).getByRole('link', { name: 'Full changelog' })).toBeVisible();
	await page.keyboard.press('Escape');
	await expect(dialog(page)).toBeHidden();
});

test('closing by clicking outside counts as seen', async ({ page, mani }) => {
	await release(page, () => '9.9.8');
	await page.goto(mani.link);
	await expect(dialog(page)).toBeVisible();
	await page.mouse.click(5, 5);
	await expect(dialog(page)).toBeHidden();
	expect(await seen(page)).toBe('9.9.8');

	await page.reload();
	await expect(page.getByRole('button', { name: 'mani 9.9.8' })).toBeVisible();
	await expect(dialog(page)).toBeHidden();
});

test('after an update, the notes of every release skipped show, newest first', async ({ page, mani }) => {
	let version = '9.9.7';
	await release(page, () => version);
	await page.goto(mani.link);
	await dialog(page).getByRole('button', { name: 'Got it' }).click();
	await expect(dialog(page)).toBeHidden();

	version = '9.9.9';
	await page.reload();
	const headings = dialog(page).getByRole('heading', { level: 3 });
	await expect(headings).toHaveText(['9.9.9', '9.9.8']);
	await expect(dialog(page).getByText('Notes of nine nine seven.')).toBeHidden();
});
