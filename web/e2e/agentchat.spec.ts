import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import type { Page } from '@playwright/test';
import { expect, signInWithOllama, test } from './fixtures.ts';

const HELPER = `identity:
  name: helper
  description: "Reads notes and runs small commands"
  provider: ollama
  model: qwen3.5:9b
  prompt: "help"
capabilities:
  tools: [read, bash]
context:
  inject: false
policy:
  tools:
    read: allow
    bash: ask
`;

/** Opens the menu of who answers, from the button that says who does now, and picks another. */
async function pick(page: Page, now: string, next: RegExp) {
	await page.getByRole('button', { name: now, exact: true }).click();
	await page.getByRole('menuitem', { name: next }).click();
}

const box = (page: Page) => page.getByLabel('Write a message…');
const asks = (page: Page) => page.getByRole('alert').filter({ hasText: 'asks to use' });

async function say(page: Page, text: string) {
	await expect(page.getByRole('button', { name: 'Stop', exact: true })).toBeHidden();
	await box(page).fill(text);
	await page.keyboard.press('Enter');
}

function seed(dir: string) {
	mkdirSync(join(dir, 'agents'), { recursive: true });
	writeFileSync(join(dir, 'agents/helper.yaml'), HELPER);
	writeFileSync(join(dir, 'notes.txt'), 'buy more coffee\n');
}

test('an agent reads a file of the folder, and the call stays after a reload', async ({ page, mani }) => {
	seed(mani.home);
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/agents/agents/helper.yaml');
	await page.getByRole('link', { name: 'Try in chat' }).click();
	await expect(page.getByRole('heading', { name: 'Talk with helper' })).toBeVisible();

	await page.getByLabel('Write a message…').fill('please read notes');
	await page.keyboard.press('Enter');
	await expect(page.getByText('The tool said: buy more coffee')).toBeVisible();
	const call = page.locator('details.tool', { hasText: 'notes.txt' });
	await expect(call).toBeVisible();
	await expect(call.getByText('Done')).toBeVisible();
	const meter = page.getByTestId('context-meter').locator('summary');
	await expect(meter).toContainText(/~[\d,]+ \/ 4,096/);
	// The conversation is on disk once the turn is over.
	await expect(page.getByRole('button', { name: 'Stop', exact: true })).toBeHidden();
	const before = await meter.textContent();
	const id = new URL(page.url()).searchParams.get('c')!;
	const stored = JSON.parse(readFileSync(join(mani.home, '.mani/sessions', id + '.json'), 'utf8'));
	expect(stored.context.estimated_input).toBeGreaterThan(0);
	expect(stored.compaction).toBeUndefined();
	expect(readFileSync(join(mani.home, 'agents/helper.yaml'), 'utf8')).toBe(HELPER);

	await page.reload();
	await expect(page.locator('details.tool', { hasText: 'notes.txt' })).toBeVisible();
	await expect(page.getByText('The tool said: buy more coffee')).toBeVisible();
	await expect(meter).toHaveText(before!);
	await meter.click();
	await expect(page.getByTestId('context-meter')).toContainText('Endpoint');
	await page.screenshot({ path: 'test-results/context-agent-meter.png', animations: 'disabled' });
});

test('a tool on "Ask" waits in the conversation: once, for the conversation, deny', async ({ page, mani }) => {
	seed(mani.home);
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/chat?agent=agents%2Fhelper.yaml');

	const send = async (text: string) => {
		// The reply's text shows before its turn is over, and Enter does nothing until then.
		await expect(page.getByRole('button', { name: 'Stop', exact: true })).toBeHidden();
		await page.getByLabel('Write a message…').fill(text);
		await page.keyboard.press('Enter');
	};

	await send('run it');
	const ask = page.getByRole('alert').filter({ hasText: 'asks to use' });
	await expect(ask).toContainText('echo hello-from-bash');
	await ask.getByRole('button', { name: 'Allow once' }).click();
	await expect(page.getByText('The tool said: hello-from-bash')).toBeVisible();

	await send('run it again');
	await page.getByRole('alert').filter({ hasText: 'asks to use' }).getByRole('button', { name: 'Allow for this conversation' }).click();
	await expect(page.getByText('The tool said: hello-from-bash').nth(1)).toBeVisible();

	await send('run it a third time');
	await expect(page.getByText('The tool said: hello-from-bash').nth(2)).toBeVisible();
	await expect(page.getByRole('alert').filter({ hasText: 'asks to use' })).toHaveCount(0);

	// A new conversation with the same agent asks again, and a denial stops the command.
	await page.getByRole('link', { name: 'New conversation' }).click();
	await pick(page, 'Assistant', /helper/);
	await send('run it');
	await page.getByRole('alert').filter({ hasText: 'asks to use' }).getByRole('button', { name: 'Deny' }).click();
	await expect(page.getByText(/The tool said: .*blocked/)).toBeVisible();

	expect(readFileSync(join(mani.home, 'agents/helper.yaml'), 'utf8')).toBe(HELPER);
});

test('switch from the model to an agent, to the assistant and back, with a line that says so', async ({ page, mani }) => {
	seed(mani.home);
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/chat');
	await pick(page, 'Assistant', /Model only/);
	await page.getByLabel('Write a message…').fill('hello');
	await page.keyboard.press('Enter');
	await expect(page.getByText('Hello there, friend')).toBeVisible();
	await expect(page.getByRole('button', { name: 'Stop', exact: true })).toBeHidden();

	await pick(page, 'Model only', /helper/);
	await expect(page.getByText(/From here, the agent helper answers/)).toBeVisible();
	await expect(page.getByLabel('Model')).toBeHidden();

	await page.getByRole('button', { name: 'Remove the agent' }).click();
	await expect(page.getByText('From here, the assistant answers with llama3.2:3b.')).toBeVisible();
	await expect(page.getByLabel('Model')).toBeVisible();
	await pick(page, 'Assistant', /Model only/);
	await expect(page.getByText(/answers alone, without tools/)).toBeVisible();
});

test('opening a tool card does not squash the cards next to it', async ({ page, mani }) => {
	seed(mani.home);
	await page.setViewportSize({ width: 1000, height: 500 });
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/agents/agents/helper.yaml');
	await page.getByRole('link', { name: 'Try in chat' }).click();
	for (const n of [1, 2]) {
		await page.getByLabel('Write a message…').fill('please read notes');
		await page.keyboard.press('Enter');
		await expect(page.getByText('The tool said: buy more coffee')).toHaveCount(n);
		await expect(page.getByRole('button', { name: 'Stop', exact: true })).toBeHidden();
	}
	const cards = page.locator('details.tool');
	await expect(cards).toHaveCount(2);
	for (const c of await cards.all()) expect((await c.boundingBox())!.height).toBeGreaterThan(30);
	const closed = (await cards.nth(1).boundingBox())!.height;
	await cards.nth(0).locator('summary').click();
	await expect(cards.nth(0)).toHaveAttribute('open', '');
	expect((await cards.nth(1).boundingBox())!.height).toBe(closed);
	expect((await cards.nth(0).locator('.body').boundingBox())!.height).toBeGreaterThan(40);
	await page.screenshot({ path: 'test-results/tool-cards-open.png', animations: 'disabled' });
});

const agentYaml = (name: string, rest: string) =>
	`identity: { name: ${name}, description: About ${name}, provider: ollama, model: "qwen3.5:9b" }\ncontext: { inject: false }\n${rest}`;

test('a new conversation has the assistant: it reads freely and asks before writing', async ({ page, mani }) => {
	seed(mani.home);
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/chat');
	await expect(page.getByRole('heading', { name: 'Talk with the assistant' })).toBeVisible();

	await say(page, 'please read notes');
	await expect(page.getByText('The tool said: buy more coffee')).toBeVisible();
	await expect(asks(page)).toHaveCount(0);

	await say(page, 'write it');
	await expect(asks(page)).toContainText('assistant asks to use write');
	expect(existsSync(join(mani.home, 'out.txt'))).toBe(false);
	await asks(page).getByRole('button', { name: 'Allow once' }).click();
	await expect.poll(() => existsSync(join(mani.home, 'out.txt'))).toBe(true);
	await expect(page.getByRole('complementary', { name: 'Conversations' }).getByRole('link', { name: /Assistant/ })).toBeVisible();
});

test('a delegation is a card, live and after a reload, and the request says who called', async ({ page, mani }) => {
	seed(mani.home);
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/chat');
	await say(page, 'delegate helper: run it');
	const card = page.locator('details.delegation');
	await expect(card.locator('summary')).toContainText('Running');
	await expect(asks(page)).toContainText('helper, called by assistant, asks to use bash');
	await page.screenshot({ path: 'test-results/delegation-live.png', animations: 'disabled' });
	await asks(page).getByRole('button', { name: 'Allow once' }).click();
	await expect(card.locator('summary')).toContainText('Done');
	await expect(page.getByRole('button', { name: 'Stop', exact: true })).toBeHidden();

	await page.reload();
	await expect(card).toHaveCount(1);
	await expect(card.locator('summary')).toContainText('helper');
	await expect(card.locator('summary')).toContainText('run it');
	await card.locator('summary').click();
	await expect(card.getByRole('listitem')).toHaveText(/bash\s+echo hello-from-bash\s+Done/);
	await expect(card.getByText('The tool said: hello-from-bash')).toBeVisible();
	await page.screenshot({ path: 'test-results/delegation-saved.png', animations: 'disabled' });
});

test('what the caller denies stays denied in the agent it calls', async ({ page, mani }) => {
	seed(mani.home);
	writeFileSync(join(mani.home, 'agents/lead.yaml'), agentYaml('lead', 'capabilities: { tools: [delegate] }\npolicy: { tools: { bash: deny } }\n'));
	writeFileSync(join(mani.home, 'agents/free.yaml'), agentYaml('free', 'capabilities: { tools: [bash] }\npolicy: { tools: { bash: allow } }\n'));
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/chat?agent=agents%2Flead.yaml');
	await say(page, 'delegate free: run it');
	const card = page.locator('details.delegation');
	await expect(card.locator('summary')).toContainText('Done');
	await card.locator('summary').click();
	await expect(card.getByRole('listitem')).toHaveText(/bash\s+echo hello-from-bash\s+Denied/);
	await expect(asks(page)).toHaveCount(0);
	await expect(page.getByText('The tool said: hello-from-bash')).toHaveCount(0);
});

test('@name, completed from the keyboard, sends one message to an agent', async ({ page, mani }) => {
	seed(mani.home);
	writeFileSync(join(mani.home, 'agents/hermit.yaml'), agentYaml('hermit', 'policy: { tools: { default: allow } }\n'));
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/chat');
	await pick(page, 'Assistant', /Model only/);
	await box(page).pressSequentially('@he');
	const options = page.getByRole('listbox', { name: 'Agents to call for this message' }).getByRole('option');
	await expect(options).toHaveText([/@helper/, /@hermit/]);
	await page.screenshot({ path: 'test-results/mention.png', animations: 'disabled' });
	await page.keyboard.press('ArrowDown');
	await expect(options.nth(1)).toHaveAttribute('aria-selected', 'true');
	await page.keyboard.press('ArrowUp');
	await page.keyboard.press('Enter');
	await expect(box(page)).toHaveValue('@helper ');
	await expect(options).toHaveCount(0);
	await page.keyboard.type('please read notes');
	await page.keyboard.press('Enter');
	const reply = page.locator('.msg.assistant', { hasText: 'The tool said: buy more coffee' });
	await expect(reply.locator('.who')).toContainText('helper');

	await say(page, 'hello');
	await expect(page.locator('.msg.assistant', { hasText: 'Hello there, friend' }).locator('.who')).toContainText('llama3.2:3b');
	await expect(page.getByRole('button', { name: 'Stop', exact: true })).toBeHidden();
	await page.reload();
	await expect(reply.locator('.who')).toContainText('helper');
	await expect(page.getByRole('button', { name: 'Model only', exact: true })).toBeVisible();
});

/** The card of the agent the fake model proposes when asked to create one. */
const draftCard = (page: Page) => page.getByRole('region', { name: 'Draft of coffee-counter' });

test('an agent made by talking: corrected by the model, saved by a click, then called', async ({ page, mani }) => {
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/chat');
	await say(page, 'create an agent that counts the coffee in my notes');
	const card = draftCard(page);
	const file = join(mani.home, 'agents/coffee-counter.yaml');
	const complete = async () => {
		await expect(card).toHaveCount(1); // the refused proposal has none
		await expect(card).toContainText('Counts the coffee you still have to buy.');
		await expect(card).toContainText(/read/i);
		await expect(card).toContainText(/ask/i);
		await expect(card).toContainText('The notes are in notes.txt');
		await expect(card).not.toContainText('Runs on its own');
		await expect(card.getByRole('button', { name: 'Open in the workbench' })).toBeVisible();
		await expect(card.getByRole('button', { name: 'Save', exact: true })).toBeVisible();
		await expect(page.getByRole('button', { name: 'Stop', exact: true })).toBeHidden();
		expect(existsSync(file)).toBe(false);
	};
	await complete();
	await expect(asks(page)).toHaveCount(0);
	await page.reload();
	await complete();
	await page.screenshot({ path: 'test-results/m8-5/draft.png', animations: 'disabled' });

	await card.getByRole('button', { name: 'Save', exact: true }).click();
	await expect(card).toContainText('Saved');
	await expect(card).toContainText('@coffee-counter');
	await page.screenshot({ path: 'test-results/m8-5/draft-saved.png', animations: 'disabled' });
	expect(readFileSync(file, 'utf8')).toContain('    bash: ask\n');

	await say(page, '@coffee-counter hello');
	await expect(page.locator('.msg.assistant', { hasText: 'Hello there, friend' }).locator('.who')).toContainText('coffee-counter');
});

test('@agent-builder answers where the agent of the conversation leaves the model to the settings', async ({ page, mani }) => {
	seed(mani.home);
	writeFileSync(join(mani.home, 'agents/plain.yaml'), 'identity: { name: plain, prompt: "help" }\n');
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/chat?agent=agents%2Fplain.yaml');
	await say(page, '@agent-builder create an agent that counts');
	await expect(page.locator('.msg.assistant .who').last()).toContainText('agent-builder');
	await expect(page.getByText('Hello there, friend')).toBeVisible();
});

test('a draft that runs on its own says when, and opens in the workbench unsaved', async ({ page, mani }) => {
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/chat');
	await say(page, 'create an agent that counts the coffee every day');
	const card = draftCard(page);
	await expect(card).toContainText('Runs on its own');
	await expect(card).toContainText('07:30');
	await expect(page.getByRole('button', { name: 'Stop', exact: true })).toBeHidden();
	await page.screenshot({ path: 'test-results/m8-5/draft-schedule.png', animations: 'disabled' });

	await card.getByRole('button', { name: 'Open in the workbench' }).click();
	await expect(page).toHaveURL(mani.url + '/agents/new');
	await expect(page.locator('#f-name')).toHaveValue('coffee-counter');
	expect(existsSync(join(mani.home, 'agents/coffee-counter.yaml'))).toBe(false);
});

test('Customize writes the assistant of this folder once, and opens it', async ({ page, mani }) => {
	await signInWithOllama(page, mani);
	await page.goto(mani.url + '/chat');
	await page.getByRole('button', { name: 'Assistant', exact: true }).click();
	await page.screenshot({ path: 'test-results/picker.png', animations: 'disabled' });
	await page.getByRole('menuitem', { name: /Customize the assistant/ }).click();
	await expect(page).toHaveURL(mani.url + '/agents/agents/assistant.yaml');
	const file = join(mani.home, 'agents/assistant.yaml');
	const mine = readFileSync(file, 'utf8').replace('Reads your files', 'Serves tea and reads your files');
	expect(mine).toContain('Serves tea');

	writeFileSync(file, mine);
	await page.goto(mani.url + '/chat');
	await expect(page.getByText(/Serves tea/)).toBeVisible();
	await pick(page, 'Assistant', /Customize the assistant/);
	await expect(page).toHaveURL(mani.url + '/agents/agents/assistant.yaml');
	expect(readFileSync(file, 'utf8')).toBe(mine);

	writeFileSync(file, mine + 'nonsense: 1\n');
	await page.goto(mani.url + '/chat');
	await page.getByRole('button', { name: 'Assistant', exact: true }).click();
	await expect(page.getByText(/the included assistant answers until you fix it/)).toBeVisible();
});

test('a model without tools says so, and Model only takes over with the message', async ({ page, context, mani }) => {
	await page.goto(mani.link);
	await page.evaluate(async (baseUrl) => {
		const r = await fetch('/api/providers/plain', {
			method: 'PUT', headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({ type: 'ollama', label: 'Plain', baseUrl, models: ['no-tools:1b'] })
		});
		if (!r.ok) throw new Error(await r.text());
	}, mani.ollama);
	await page.goto(mani.url + '/chat');
	await say(page, 'slow hello');
	await expect(page).toHaveURL(/\?c=/);
	const other = await context.newPage(); // a tab opened during the reply names the model too
	await other.goto(page.url());
	await expect(other.getByText('Still answering.')).toBeVisible();
	const refused = { hasText: 'no-tools:1b cannot use tools' };
	const notice = page.getByRole('alert').filter(refused);
	await expect(notice).toBeVisible();
	await expect(other.getByRole('alert').filter(refused)).toBeVisible();
	await other.close();
	await page.screenshot({ path: 'test-results/no-tools.png', animations: 'disabled' });
	await notice.getByRole('button', { name: 'Switch to Model only' }).click();
	await expect(notice).toBeHidden();
	await expect(box(page)).toHaveValue('slow hello');
	await box(page).fill('hello');
	await page.keyboard.press('Enter');
	await expect(page.getByText('Hello there, friend')).toBeVisible();
});
