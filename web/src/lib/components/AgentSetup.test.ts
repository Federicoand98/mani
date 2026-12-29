import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { flushSync } from 'svelte';
import { createClassComponent } from 'svelte/legacy';
import AgentSetup from './AgentSetup.svelte';
import { ManifestState } from '../agents/editor.svelte.ts';
import { agentsApi, api, secretsApi } from '../api/client.ts';
import { app } from '../state.svelte.ts';

class Draft extends ManifestState {
	override scheduleCheck() {}
}

let component: ReturnType<typeof createClassComponent> | undefined;
const onerrors = vi.fn<(errors: string[]) => void>();
const template = `# Keep this heading.
identity:
  name: helper  # Keep the name comment.
  provider: local
  model: small
  prompt: !include instructions.md
capabilities:
  tools:
    - read  # Reading stays included.
    - bash
    - name: external
      command: node
      args: ["--safe", ""]
      env: { KEY: "\${TOKEN}" }
      schema:
        type: object
        properties: { query: { type: string } }
policy:
  tools: { default: ask, read: allow }
# Keep this final note.
`;

function setup(section: 'agent' | 'tools' | 'policy' | 'context' | 'output' | 'limits' | 'run' | 'records', text = template) {
	const ed = new Draft('helper.yaml', text);
	component = createClassComponent({ component: AgentSetup, target: document.body, props: { ed, section, onerrors } });
	flushSync();
	return ed;
}

function control(path: string) {
	const found = [...document.querySelectorAll<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>('input[data-path], textarea[data-path], select[data-path]')]
		.find((element) => element.dataset.path === path);
	if (!found) throw new Error(`Missing control ${path}`);
	return found;
}

function input(path: string, value: string) {
	const element = control(path);
	element.value = value;
	element.dispatchEvent(new Event(element.tagName === 'SELECT' ? 'change' : 'input', { bubbles: true }));
	flushSync();
}

function click(text: string, within: ParentNode = document) {
	const button = [...within.querySelectorAll<HTMLButtonElement>('button')].find((item) => item.textContent?.trim() === text);
	if (!button) throw new Error(`Missing button ${text}`);
	button.click();
	flushSync();
}

function verdict(name: string, text: string) {
	const group = [...document.querySelectorAll<HTMLElement>('.seg[data-path]')].find((item) => item.dataset.path === `policy.tools.${name}`);
	if (!group) throw new Error(`Missing policy ${name}`);
	click(text, group);
}

beforeEach(() => {
	app.providersLoaded = true;
	app.providers = [{ name: 'local', label: 'Local', enabled: true, local: true, auth: 'none', baseUrl: '', custom: false }];
	vi.spyOn(api, 'models').mockResolvedValue({ models: ['small', 'large'] });
	vi.spyOn(secretsApi, 'list').mockResolvedValue({ secrets: [] });
	onerrors.mockClear();
});

afterEach(() => {
	component?.$destroy();
	component = undefined;
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

it('mounts every section without changing a commented template or its include', () => {
	const ed = setup('agent');
	expect(ed.text).toBe(template);
	expect(document.querySelectorAll('[data-section]')).toHaveLength(8);
	expect(document.querySelectorAll('[data-section]:not([hidden])')).toHaveLength(1);
	expect(document.getElementById('f-prompt')).toBeNull();
	expect(document.querySelector('[data-path="identity.prompt"]')?.textContent).toContain('instructions.md');
	input('identity.name', 'reader');
	expect(ed.text).toContain('name: reader  # Keep the name comment.');
	expect(ed.text).toContain('prompt: !include instructions.md');
	expect(ed.text).toContain('# Keep this final note.');
	expect(document.querySelector('details')).toBeNull();
});

it('separates built-in inclusion from inherited and explicit policy decisions', () => {
	const ed = setup('policy');
	expect(document.querySelector('#setup-policy-access')?.textContent).not.toContain('Off');
	verdict('bash', 'Deny');
	expect(ed.str(['policy', 'tools', 'bash'])).toBe('deny');
	expect(ed.toolNames()).toContain('bash');
	verdict('default', 'Allow');
	expect(ed.str(['policy', 'tools', 'default'])).toBe('allow');
	expect(ed.str(['policy', 'tools', 'read'])).toBe('allow');
	(document.querySelector('[aria-label="Use default for bash"]') as HTMLButtonElement).click();
	flushSync();
	expect(ed.has(['policy', 'tools', 'bash'])).toBe(false);
	const builtin = document.querySelector<HTMLInputElement>('[data-tool="bash"]')!;
	builtin.checked = false;
	builtin.dispatchEvent(new Event('change', { bubbles: true }));
	flushSync();
	expect(ed.toolNames()).not.toContain('bash');
	expect(ed.str(['policy', 'tools', 'default'])).toBe('allow');
	expect(ed.text).toContain('- read  # Reading stays included.');
});

it('adds arbitrary MCP policy overrides and blocks duplicate names', () => {
	const ed = setup('policy');
	const name = document.querySelector<HTMLInputElement>('.override-add input')!;
	name.value = 'docs.search';
	name.dispatchEvent(new Event('input', { bubbles: true }));
	click('+ Tool override');
	expect(ed.str(['policy', 'tools', 'docs.search'])).toBe('ask');
	verdict('docs.search', 'Deny');
	expect(ed.str(['policy', 'tools', 'docs.search'])).toBe('deny');
	name.value = 'read';
	name.dispatchEvent(new Event('input', { bubbles: true }));
	click('+ Tool override');
	expect(onerrors.mock.lastCall?.[0]).toContain('Choose a unique tool name.');
	expect(ed.str(['policy', 'tools', 'read'])).toBe('allow');
	(document.querySelector('[aria-label="Remove override docs.search"]') as HTMLButtonElement).click();
	flushSync();
	expect(ed.has(['policy', 'tools', 'docs.search'])).toBe(false);
});

it('keeps invalid JSON drafts and errors across section changes and leaves valid YAML untouched', () => {
	const ed = setup('output');
	const before = ed.text;
	input('output.schema', '{"type":');
	expect(ed.text).toBe(before);
	expect(control('output.schema').getAttribute('aria-invalid')).toBe('true');
	expect(onerrors.mock.lastCall?.[0].some((error) => error.startsWith('output.schema:'))).toBe(true);
	component!.$set({ section: 'agent' });
	flushSync();
	expect((document.querySelector('[data-section="output"]') as HTMLElement).hidden).toBe(true);
	component!.$set({ section: 'output' });
	flushSync();
	expect(control('output.schema').value).toBe('{"type":');
	input('output.schema', '{"type":"array"}');
	expect(ed.has(['output', 'schema'])).toBe(false);
	expect(onerrors.mock.lastCall?.[0].join()).toContain('Schema type must be "object".');
	input('output.schema', '{"type":"object","properties":{"label":{"type":"string","enum":["yes","no"]}},"required":["label"]}');
	expect(ed.str(['output', 'schema', 'type'])).toBe('object');
	expect(ed.strings(['output', 'schema', 'properties', 'label', 'enum'])).toEqual(['yes', 'no']);
	expect(onerrors.mock.lastCall?.[0]).toEqual([]);
	expect(ed.text).toContain('prompt: !include instructions.md');
	input('output.schema', '');
	expect(ed.has(['output'])).toBe(false);
});

it('edits every custom tool field, validates environment and arguments, and preserves unrelated comments', () => {
	const ed = setup('tools');
	click('Custom');
	input('capabilities.tools[2].name', 'script');
	input('capabilities.tools[2].description', 'Search docs');
	input('capabilities.tools[2].command', 'python');
	input('capabilities.tools[2].risk', 'execute');
	expect(ed.str(['capabilities', 'tools', 2, 'risk']), ed.text).toBe('execute');
	input('capabilities.tools[2].args', '["-c", "", "two words"]');
	input('capabilities.tools[2].env', '{"KEY":42}');
	expect(ed.map(['capabilities', 'tools', 2, 'env'])).toEqual({ KEY: '${TOKEN}' });
	expect(onerrors.mock.lastCall?.[0].join()).toContain('Environment values must be strings.');
	input('capabilities.tools[2].env', '{"KEY":"${NEW_TOKEN}"}');
	input('capabilities.tools[2].schema', '{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}');
	expect(ed.str(['capabilities', 'tools', 2, 'command'])).toBe('python');
	expect(ed.strings(['capabilities', 'tools', 2, 'args'])).toEqual(['-c', '', 'two words']);
	expect(ed.str(['capabilities', 'tools', 2, 'risk']), ed.text).toBe('execute');
	expect(ed.strings(['capabilities', 'tools', 2, 'schema', 'required'])).toEqual(['q']);
	expect(ed.map(['capabilities', 'tools', 2, 'env'])).toEqual({ KEY: '${NEW_TOKEN}' });
	expect(onerrors.mock.lastCall?.[0]).toEqual([]);
	expect(ed.text).toContain('- read  # Reading stays included.');
	expect(ed.text).toContain('# Keep this heading.');
	expect(ed.text).toContain('prompt: !include instructions.md');
});

it('edits MCP and all subagent fields with exact manifest paths', () => {
	const ed = setup('tools');
	click('MCP');
	click('+ Add MCP server');
	input('capabilities.mcp[0].name', 'docs');
	input('capabilities.mcp[0].command', 'node');
	input('capabilities.mcp[0].args', '["server.js","--stdio"]');
	click('Subagents');
	click('+ Add subagent');
	input('capabilities.subagents[0].name', 'research');
	input('capabilities.subagents[0].description', 'Find sources');
	input('capabilities.subagents[0].model', 'large');
	input('capabilities.subagents[0].tools', '["read","grep"]');
	input('capabilities.subagents[0].prompt', 'Search first.');
	expect(ed.map(['capabilities', 'mcp', 0])).toEqual({ name: 'docs', command: 'node', args: ['server.js', '--stdio'] });
	expect(ed.map(['capabilities', 'subagents', 0])).toEqual({ name: 'research', description: 'Find sources', model: 'large', tools: ['read', 'grep'], prompt: 'Search first.' });
	click('Remove subagent');
	click('MCP');
	click('Remove server');
	expect(ed.list(['capabilities', 'subagents'])).toEqual([]);
	expect(ed.list(['capabilities', 'mcp'])).toEqual([]);
});

// The labels of the fields shown in a subagent entry; the tab itself may be closed.
function subagentFields(index: number) {
	const entry = document.querySelector<HTMLElement>(`[data-path="capabilities.subagents[${index}]"]`);
	if (!entry) throw new Error(`Missing subagent ${index}`);
	const order = ['Name', 'Description', 'Agent file', 'Model', 'Tools (JSON)', 'Instructions'];
	const shown = [...entry.querySelectorAll('label')]
		.filter((label) => {
			const hidden = label.closest('[hidden]');
			return !hidden || !entry.contains(hidden);
		})
		.map((label) => label.textContent?.trim() ?? '');
	return shown.sort((a, b) => order.indexOf(a) - order.indexOf(b));
}

it('adds an agent file to a subagent, hiding the fields the file replaces (M8.5-4)', () => {
	const ed = setup('tools');
	click('Subagents');
	click('+ Add subagent');
	expect(subagentFields(0)).toEqual(['Name', 'Description', 'Agent file', 'Model', 'Tools (JSON)', 'Instructions']);
	expect(control('capabilities.subagents[0].agent').value).toBe('');
	input('capabilities.subagents[0].agent', './reviewer.yaml');
	expect(ed.str(['capabilities', 'subagents', 0, 'agent'])).toBe('./reviewer.yaml');
	expect(ed.text).toContain('agent: ./reviewer.yaml');
	expect(subagentFields(0)).toEqual(['Name', 'Description', 'Agent file']);
	input('capabilities.subagents[0].agent', '');
	expect(subagentFields(0)).toEqual(['Name', 'Description', 'Agent file', 'Model', 'Tools (JSON)', 'Instructions']);
});

it.each([
	['model', 'model: large', 'Model'],
	['tools', 'tools: [read]', 'Tools (JSON)'],
	['prompt', 'prompt: Search first.', 'Instructions']
])('keeps a filled %s visible next to an agent file, so the conflict can be fixed (M8.5-4)', (_, line, label) => {
	setup('tools', `capabilities:\n  tools: [delegate]\n  subagents:\n    - agent: ./reviewer.yaml\n      ${line}\n`);
	expect(control('capabilities.subagents[0].agent').value).toBe('./reviewer.yaml');
	expect(subagentFields(0)).toEqual(['Name', 'Description', 'Agent file', label]);
});

it('keeps the subagent when its only field, the agent file, is emptied to type another', () => {
	const ed = setup('tools', 'capabilities:\n  tools: [delegate]\n  subagents:\n    - agent: ./reviewer.yaml\n');
	input('capabilities.subagents[0].agent', '');
	expect(ed.list(['capabilities', 'subagents'])).toHaveLength(1);
	input('capabilities.subagents[0].agent', './writer.yaml');
	expect(ed.map(['capabilities', 'subagents', 0])).toEqual({ agent: './writer.yaml' });
});

it('hides an empty tools list next to an agent file', () => {
	setup('tools', 'capabilities:\n  tools: [delegate]\n  subagents:\n    - agent: ./reviewer.yaml\n      tools: []\n');
	expect(subagentFields(0)).toEqual(['Name', 'Description', 'Agent file']);
});

it('keeps a tools draft that does not parse visible next to an agent file', () => {
	setup('tools', 'capabilities:\n  tools: [delegate]\n  subagents:\n    - name: research\n');
	input('capabilities.subagents[0].tools', '["read"');
	input('capabilities.subagents[0].agent', './reviewer.yaml');
	expect(subagentFields(0)).toContain('Tools (JSON)');
});

it('adds deny-only block rules, redaction and host lists', () => {
	const ed = setup('policy');
	click('Blocked calls');
	click('+ Block a call');
	input('policy.rules[0].tool', 'bash');
	input('policy.rules[0].label', 'No sudo');
	input('policy.rules[0].pattern', '^sudo');
	expect(ed.str(['policy', 'rules', 0, 'action'])).toBe('deny');
	expect(document.querySelector('[data-path="policy.rules[0].action"]')).toBeNull();
	click('Masked output');
	click('+ Mask a pattern');
	input('policy.redact[0].pattern', 'token=\\S+');
	input('policy.redact[0].with', 'token=[hidden]');
	click('Network');
	input('policy.network.allow', 'docs.example.test\napi.example.test\n');
	input('policy.network.deny', '*.internal');
	expect(ed.strings(['policy', 'network', 'allow'])).toEqual(['docs.example.test', 'api.example.test']);
	expect(ed.str(['policy', 'redact', 0, 'with'])).toBe('token=[hidden]');
	expect(ed.text).toContain('# Keep this final note.');
});

it('turns the notes on with their folder, and says who shares it', () => {
	const ed = setup('context');
	const box = [...document.querySelectorAll('label')].find((l) => l.textContent?.trim() === 'Keep notes between runs')?.querySelector('input');
	const folder = () => document.querySelector<HTMLInputElement>('input[data-path="context.notes.path"]');
	const hidden = () => !folder() || folder()!.closest('[hidden]') !== null;
	expect(box?.checked).toBe(false);
	expect(hidden()).toBe(true);
	box!.click();
	flushSync();
	expect(ed.map(['context', 'notes'])).toEqual({ enabled: true, path: 'notes/helper' });
	expect(hidden()).toBe(false);
	expect(document.querySelector(`label[for="${folder()!.id}"]`)?.textContent?.trim()).toBe('Notes folder');
	input('context.notes.path', 'shared');
	expect(ed.str(['context', 'notes', 'path'])).toBe('shared');

	const warning = () => document.querySelector('[data-section="context"]')?.textContent;
	expect(warning()).not.toContain('Also used by');
	ed.notesSharedWith = [{ name: 'a', path: 'a.yaml' }, { name: 'b', path: 'b.yaml' }];
	flushSync();
	expect(warning()).toContain('Also used by a, b');

	box!.click();
	flushSync();
	expect(ed.map(['context', 'notes'])).toEqual({ enabled: false });
	ed.notesPath = 'notes/before-the-rename'; // off and on again: the notes it has
	box!.click();
	flushSync();
	expect(ed.str(['context', 'notes', 'path'])).toBe('notes/before-the-rename');
	box!.click();
	flushSync();
	expect(hidden()).toBe(true);
	expect(ed.text).toContain('# Keep this final note.');
});

it('edits context strategies, all seven limits, every trigger type and scheduler and journal fields', () => {
	const ed = setup('context');
	input('context.compaction.mode', 'summary');
	input('context.compaction.keep_turns', '3');
	input('context.compaction.mode', 'trim');
	input('context.compaction.keep', '12');
	input('context.window', '8192');
	expect(ed.num(['context', 'compaction', 'keep_turns'])).toBe(3);
	for (const [name, value] of Object.entries({ max_tokens: '8000', max_output_tokens: '1000', max_tool_calls: '20', max_iterations: '10', max_duration: '5m', tool_timeout: '30s', subagent_depth: '2' })) input(`limits.${name}`, value);
	expect(Object.keys(ed.map(['limits']))).toHaveLength(7);
	click('+ Add trigger');
	input('run.triggers[0].name', 'scheduled');
	input('run.triggers[0].every', '15m');
	input('run.triggers[0].type', 'daily');
	input('run.triggers[0].at', '08:15');
	input('run.triggers[0].type', 'webhook');
	input('run.triggers[0].addr', ':9090');
	input('run.triggers[0].path', '/jobs');
	input('run.triggers[0].token', '${HOOK_TOKEN}');
	input('run.triggers[0].memory', 'persistent');
	input('run.triggers[0].prompt', 'Report changes.');
	for (const [path, value] of [
		['run.scheduler.path', './queue'], ['run.scheduler.concurrency', '2'], ['run.scheduler.max_pending', '16'],
		['run.scheduler.retry.max_attempts', '4'], ['run.scheduler.retry.backoff', '45s'], ['run.approval_timeout', '15m'],
		['observability.journal.backend', 'sqlite'], ['observability.journal.path', './runs.db'], ['observability.journal.retention', '100']
	]) input(path, value);
	expect(ed.map(['run', 'triggers', 0])).toMatchObject({ type: 'webhook', name: 'scheduled', every: '15m', at: '08:15', addr: ':9090', path: '/jobs', token: '${HOOK_TOKEN}', memory: 'persistent', prompt: 'Report changes.' });
	expect(ed.map(['run', 'scheduler'])).toEqual({ path: './queue', concurrency: 2, max_pending: 16, retry: { max_attempts: 4, backoff: '45s' } });
	expect(ed.str(['run', 'approval_timeout'])).toBe('15m');
	expect(ed.map(['observability', 'journal'])).toEqual({ backend: 'sqlite', path: './runs.db', retention: 100 });
	expect(ed.text).toContain('prompt: !include instructions.md');
});

it('retains the right invalid draft when removing an earlier custom entry', () => {
	const ed = setup('tools');
	click('Custom');
	click('+ Add custom tool');
	input('capabilities.tools[3].env', '{bad');
	input('capabilities.tools[2].env', '{also bad');
	click('Remove tool');
	expect(ed.list(['capabilities', 'tools'])).toHaveLength(3);
	expect(control('capabilities.tools[2].env').value).toBe('{bad');
	expect(onerrors.mock.lastCall?.[0]).toHaveLength(1);
	click('Remove tool');
	expect(onerrors.mock.lastCall?.[0]).toEqual([]);
});

it('does not replace a schema containing !include with serialized marker objects', () => {
	const ed = setup('output', template + 'output:\n  schema:\n    type: object\n    properties:\n      label:\n        type: string\n        enum: !include labels.txt\n');
	expect((control('output.schema') as HTMLTextAreaElement).readOnly).toBe(true);
	expect(document.querySelector('[data-section="output"]')?.textContent).toContain('labels.txt');
	input('identity.name', 'included-schema');
	expect(ed.text).toContain('enum: !include labels.txt');
});

it('patches nested JSON fields without losing schema comments or untouched fields', () => {
	const ed = setup('output', template + `output:
  schema:
    type: object
    properties:
      answer:
        type: string  # Keep the answer type.
        description: Old description
      score:
        type: number  # Keep this sibling.
    required: [answer]  # Keep the requirement.
`);
	input('output.schema', JSON.stringify({
		type: 'object',
		properties: { answer: { type: 'string', description: 'New description' }, score: { type: 'number' } },
		required: ['answer']
	}));
	expect(ed.str(['output', 'schema', 'properties', 'answer', 'description'])).toBe('New description');
	expect(ed.text).toContain('type: string  # Keep the answer type.');
	expect(ed.text).toContain('type: number  # Keep this sibling.');
	expect(ed.text).toContain('required: [answer]  # Keep the requirement.');
});

it('keeps empty JSON string values and new interpolation values intact', () => {
	const ed = setup('tools');
	input('capabilities.tools[2].env', '{"KEY":"","NEW":"${NEW_TOKEN}"}');
	input('capabilities.tools[2].args', '["--flag","","a,b","${ARG}"]');
	expect(ed.parses).toBe(true);
	expect(ed.map(['capabilities', 'tools', 2, 'env'])).toEqual({ KEY: '', NEW: '${NEW_TOKEN}' });
	expect(ed.strings(['capabilities', 'tools', 2, 'args'])).toEqual(['--flag', '', 'a,b', '${ARG}']);
	expect(onerrors.mock.lastCall?.[0]).toEqual([]);
});

it('updates form drafts after external YAML edits without discarding unrelated invalid drafts', () => {
	const ed = setup('output');
	input('output.schema', '{"type":');
	input('capabilities.tools[2].env', '{bad env');
	ed.set(['output', 'schema'], { type: 'object', properties: { answer: { type: 'string' } } });
	flushSync();
	expect(JSON.parse(control('output.schema').value)).toEqual({ type: 'object', properties: { answer: { type: 'string' } } });
	expect(control('capabilities.tools[2].env').value).toBe('{bad env');
	expect(onerrors.mock.lastCall?.[0]).toHaveLength(1);
	expect(onerrors.mock.lastCall?.[0][0]).toContain('capabilities.tools[2].env');
});

it('switches response formats only on demand and clears discarded JSON errors', () => {
	const ed = setup('output');
	const format = document.getElementById('f-output-format') as HTMLSelectElement;
	expect(format.value).toBe('text');
	expect(ed.has(['output'])).toBe(false);
	format.value = 'json';
	format.dispatchEvent(new Event('change', { bubbles: true }));
	flushSync();
	expect(ed.map(['output', 'schema'])).toEqual({ type: 'object', properties: {} });
	input('output.schema', '{invalid');
	format.value = 'text';
	format.dispatchEvent(new Event('change', { bubbles: true }));
	flushSync();
	expect(ed.has(['output'])).toBe(false);
	expect(onerrors.mock.lastCall?.[0]).toEqual([]);
});

it('reports model discovery failures explicitly and offers retry', async () => {
	vi.mocked(api.models).mockRejectedValueOnce(new Error('Model service offline'));
	setup('agent');
	await vi.waitFor(() => {
		flushSync();
		expect(document.body.textContent).toContain('Models: Model service offline');
	});
	expect(onerrors.mock.lastCall?.[0]).toContain('Models: Model service offline');
	click('Retry');
	await vi.waitFor(() => {
		flushSync();
		expect(document.body.textContent).not.toContain('Model service offline');
		expect(document.querySelectorAll('#f-model option')).toHaveLength(2);
	});
});

it('offers provider models in a dropdown and writes the selected model without changing template comments', async () => {
	const ed = setup('agent');
	await vi.waitFor(() => {
		flushSync();
		expect(document.querySelectorAll('#f-model option')).toHaveLength(2);
	});
	expect(control('identity.model').tagName).toBe('SELECT');
	input('identity.model', 'large');
	expect(ed.str(['identity', 'model'])).toBe('large');
	expect(ed.text).toContain('name: helper  # Keep the name comment.');
	expect(ed.text).toContain('prompt: !include instructions.md');
});

it('keeps an existing unlisted model visible rather than silently replacing it', async () => {
	const ed = setup('agent', template.replace('model: small', 'model: configured-model'));
	await vi.waitFor(() => {
		flushSync();
		expect(document.querySelectorAll('#f-model option')).toHaveLength(3);
	});
	expect(control('identity.model').value).toBe('configured-model');
	expect(document.querySelector('#f-model option')?.textContent).toBe('configured-model (not listed)');
	expect(ed.text).toBe(template.replace('model: small', 'model: configured-model'));
});

it('updates the dropdown for the selected provider and ignores an obsolete model response', async () => {
	let resolveLocal: (result: { models: string[] }) => void = () => {};
	app.providers = [...app.providers, { ...app.providers[0], name: 'remote', label: 'Remote' }];
	vi.mocked(api.models).mockImplementation((name) => name === 'local'
		? new Promise((resolve) => { resolveLocal = resolve; })
		: Promise.resolve({ models: ['remote-model'] }));
	setup('agent');
	input('identity.provider', 'remote');
	await vi.waitFor(() => {
		flushSync();
		expect([...document.querySelectorAll<HTMLOptionElement>('#f-model option')].map((option) => option.value)).toContain('remote-model');
	});
	resolveLocal({ models: ['obsolete-model'] });
	await Promise.resolve(); flushSync();
	const values = [...document.querySelectorAll<HTMLOptionElement>('#f-model option')].map((option) => option.value);
	expect(values).not.toContain('obsolete-model');
	expect(values).toContain('remote-model');
	expect((control('identity.model') as HTMLSelectElement).disabled).toBe(false);
});

it('reports provider discovery failures instead of silently showing an empty list', async () => {
	app.providersLoaded = false;
	app.providers = [];
	vi.spyOn(api, 'providers').mockRejectedValueOnce(new Error('Provider service offline'));
	setup('agent');
	await vi.waitFor(() => {
		flushSync();
		expect(document.body.textContent).toContain('Providers: Provider service offline');
	});
	expect(onerrors.mock.lastCall?.[0]).toContain('Providers: Provider service offline');
});

it('says that scheduled calls set to Ask wait in Approvals, and an include does not point to a File section (M6.5-9)', () => {
	setup('run', template.replace('# Keep this final note.', 'run:\n  triggers:\n    - { type: every, every: 1h, prompt: Go. }'));
	expect(document.body.textContent).toContain('wait in Approvals');
	expect(document.body.textContent).not.toContain('deny calls');
	component?.$destroy();
	document.body.innerHTML = '';
	setup('agent');
	expect(document.body.textContent).toContain('Included from instructions.md.');
	expect(document.body.textContent).not.toContain('edit in File');
});

// M7 3.2 - Workbench, tab Tools > MCP (M7-5, M7-6, M7-12).
const withMcp = (server: string) => template.replace('policy:\n', `  mcp:\n${server}policy:\n`);
const remoteDocs = withMcp('    - name: docs\n      url: https://docs.example.test/mcp\n');
const mcpTools = { ok: true, transport: 'streamable', tools: [
	{ name: 'search', description: 'Search the docs' },
	{ name: 'fetch', description: 'Fetch a page' },
	{ name: 'write', description: 'Write a note' }
] };

function openMcp(text = template) {
	const ed = setup('tools', text);
	(document.getElementById('setup-tab-tools-mcp') as HTMLButtonElement).click();
	flushSync();
	return ed;
}

function entry() {
	const found = document.querySelector<HTMLElement>('[data-path="capabilities.mcp[0]"]');
	if (!found) throw new Error('Missing MCP entry');
	return found;
}

function mode(text: 'Local' | 'Remote') {
	const group = entry().querySelector<HTMLElement>('[role="group"][aria-label="Server location"]');
	if (!group) throw new Error('Missing server location');
	return [...group.querySelectorAll<HTMLButtonElement>('button')].find((button) => button.textContent?.trim() === text)!;
}

function field(selector: string) {
	const found = entry().querySelector<HTMLInputElement>(selector);
	if (!found) throw new Error(`Missing ${selector}`);
	return found;
}

function type(element: HTMLInputElement, value: string) {
	element.value = value;
	element.dispatchEvent(new Event('input', { bubbles: true }));
	flushSync();
}

function tool(name: string) {
	return field(`input[type="checkbox"][data-mcp-tool="${name}"]`);
}

async function settle(check: () => void) {
	await vi.waitFor(() => {
		flushSync();
		check();
	});
}

it('switches an MCP server between local and remote and drops the keys of the other location (M7-12, M7-6)', () => {
	const ed = openMcp();
	click('+ Add MCP server');
	expect(mode('Local').getAttribute('aria-pressed')).toBe('true');
	expect(mode('Remote').getAttribute('aria-pressed')).toBe('false');
	expect(entry().querySelector('[data-path="capabilities.mcp[0].url"]')).toBeNull();
	expect(entry().querySelector('input[aria-label="New header name"]')).toBeNull();
	input('capabilities.mcp[0].name', 'docs');
	input('capabilities.mcp[0].command', 'node');
	input('capabilities.mcp[0].args', '["server.js"]');
	input('capabilities.mcp[0].risk', 'write');
	expect(ed.map(['capabilities', 'mcp', 0])).toEqual({ name: 'docs', command: 'node', args: ['server.js'], risk: 'write' });
	mode('Remote').click();
	flushSync();
	expect(mode('Remote').getAttribute('aria-pressed')).toBe('true');
	expect(ed.map(['capabilities', 'mcp', 0])).toEqual({ name: 'docs' });
	expect(entry().querySelector('[data-path="capabilities.mcp[0].command"]')).toBeNull();
	expect(entry().querySelector('[data-path="capabilities.mcp[0].args"]')).toBeNull();
	input('capabilities.mcp[0].url', 'https://docs.example.test/mcp');
	type(field('input[aria-label="New header name"]'), 'X-Team');
	type(field('input[aria-label="New header value"]'), 'core');
	click('+ Add header', entry());
	expect(ed.map(['capabilities', 'mcp', 0])).toEqual({ name: 'docs', url: 'https://docs.example.test/mcp', headers: { 'X-Team': 'core' } });
	mode('Local').click();
	flushSync();
	expect(ed.map(['capabilities', 'mcp', 0])).toEqual({ name: 'docs' });
	expect(entry().querySelector('[data-path="capabilities.mcp[0].url"]')).toBeNull();
	expect(ed.text).toContain('- read  # Reading stays included.');
});

it('opens a server with a url as remote and keeps an execute risk when switching to remote', () => {
	openMcp(remoteDocs);
	expect(mode('Remote').getAttribute('aria-pressed')).toBe('true');
	expect(control('capabilities.mcp[0].url').value).toBe('https://docs.example.test/mcp');
	component?.$destroy();
	document.body.innerHTML = '';
	const ed = openMcp(withMcp('    - name: shell\n      command: node\n      risk: execute\n'));
	expect(mode('Local').getAttribute('aria-pressed')).toBe('true');
	mode('Remote').click();
	flushSync();
	expect(ed.map(['capabilities', 'mcp', 0])).toEqual({ name: 'shell', risk: 'execute' });
});

it('edits, adds and removes remote headers, removing the key with the last one (M7-12)', () => {
	const ed = openMcp(withMcp('    - name: docs\n      url: https://docs.example.test/mcp\n      headers:\n        Authorization: Bearer ${DOCS_TOKEN}\n'));
	const row = entry().querySelector<HTMLElement>('[data-header="Authorization"]')!;
	expect(row).not.toBeNull();
	const value = row.querySelector<HTMLInputElement>('input[aria-label="Value of Authorization"]')!;
	expect(value.value).toBe('Bearer ${DOCS_TOKEN}');
	type(value, 'Token ${DOCS_TOKEN}');
	type(field('input[aria-label="New header name"]'), 'X-Team');
	type(field('input[aria-label="New header value"]'), 'core');
	click('+ Add header', entry());
	expect(ed.map(['capabilities', 'mcp', 0, 'headers'])).toEqual({ Authorization: 'Token ${DOCS_TOKEN}', 'X-Team': 'core' });
	click('Remove', entry().querySelector<HTMLElement>('[data-header="Authorization"]')!);
	expect(ed.map(['capabilities', 'mcp', 0, 'headers'])).toEqual({ 'X-Team': 'core' });
	click('Remove', entry().querySelector<HTMLElement>('[data-header="X-Team"]')!);
	expect(ed.has(['capabilities', 'mcp', 0, 'headers'])).toBe(false);
	expect(ed.str(['capabilities', 'mcp', 0, 'url'])).toBe('https://docs.example.test/mcp');
});

it('shows each header secret once with its state and sets one without writing it to the manifest (M7-12)', async () => {
	vi.mocked(secretsApi.list).mockResolvedValue({ secrets: [{ name: 'ORG', env: false }, { name: 'HOME_KEY', env: true }] });
	const set = vi.spyOn(secretsApi, 'set').mockResolvedValue(null);
	const ed = openMcp(withMcp(`    - name: docs
      url: https://docs.example.test/mcp
      headers:
        Authorization: Bearer \${DOCS_TOKEN}
        X-Org: \${ORG}-\${HOME_KEY}
        X-Again: \${DOCS_TOKEN}
`));
	expect(secretsApi.list).toHaveBeenCalledTimes(1);
	await settle(() => expect(entry().querySelector('[data-secret="HOME_KEY"]')?.textContent).toContain('covered by environment'));
	expect(entry().querySelectorAll('[data-secret]')).toHaveLength(3);
	expect(entry().querySelectorAll('[data-secret="DOCS_TOKEN"]')).toHaveLength(1);
	expect(entry().querySelector('[data-secret="HOME_KEY"] button')).toBeNull();
	const org = entry().querySelector<HTMLElement>('[data-secret="ORG"]')!;
	expect([...org.querySelectorAll('button')].map((button) => button.textContent?.trim())).toContain('Replace secret');
	const token = entry().querySelector<HTMLElement>('[data-secret="DOCS_TOKEN"]')!;
	click('Set secret', token);
	const secret = entry().querySelector<HTMLInputElement>('input[type="password"][aria-label="Value of secret DOCS_TOKEN"]')!;
	expect(secret).not.toBeNull();
	type(secret, 'token-value');
	const recheck = vi.spyOn(ed, 'scheduleCheck');
	click('Save', entry());
	await settle(() => expect(secretsApi.list).toHaveBeenCalledTimes(2));
	expect(set).toHaveBeenCalledWith('DOCS_TOKEN', 'token-value');
	expect(recheck).toHaveBeenCalled(); // ${DOCS_TOKEN} problems go away without a manifest edit
	expect(ed.text).not.toContain('token-value');
});

it('offers the risk choices of each location with the right default (M7-6)', () => {
	const ed = openMcp(remoteDocs);
	const remote = control('capabilities.mcp[0].risk') as HTMLSelectElement;
	expect([...remote.options].map((option) => option.value)).toEqual(['', 'network', 'execute']);
	expect(remote.options[0].textContent?.trim()).toBe('Default (network)');
	input('capabilities.mcp[0].risk', 'execute');
	expect(ed.str(['capabilities', 'mcp', 0, 'risk'])).toBe('execute');
	input('capabilities.mcp[0].risk', '');
	expect(ed.has(['capabilities', 'mcp', 0, 'risk'])).toBe(false);
	mode('Local').click();
	flushSync();
	const local = control('capabilities.mcp[0].risk') as HTMLSelectElement;
	expect([...local.options].map((option) => option.value)).toEqual(['', 'none', 'network', 'write', 'execute']);
	expect(local.options[0].textContent?.trim()).toBe('Default (execute)');
	input('capabilities.mcp[0].risk', 'none');
	expect(ed.str(['capabilities', 'mcp', 0, 'risk'])).toBe('none');
});

it('disables Test connection for a server without a name', () => {
	openMcp();
	click('+ Add MCP server');
	const button = [...entry().querySelectorAll<HTMLButtonElement>('button')].find((item) => item.textContent?.trim() === 'Test connection');
	expect(button?.disabled).toBe(true);
});

it('tests the connection and writes tools from the checkboxes in server order (M7-12, M7-5)', async () => {
	const test = vi.spyOn(agentsApi, 'testMcp').mockResolvedValue(mcpTools);
	const ed = openMcp(remoteDocs);
	const text = ed.text;
	click('Test connection', entry());
	expect(test).toHaveBeenCalledWith({ text, path: 'helper.yaml', server: 'docs' });
	await settle(() => expect(entry().textContent).toContain('Connected over streamable'));
	expect(entry().textContent).toContain('Search the docs');
	expect(entry().textContent).toContain('Fetch a page');
	expect(['search', 'fetch', 'write'].map((name) => tool(name).checked)).toEqual([true, true, true]);
	expect(ed.has(['capabilities', 'mcp', 0, 'tools'])).toBe(false);
	tool('search').click();
	flushSync();
	expect(ed.strings(['capabilities', 'mcp', 0, 'tools'])).toEqual(['fetch', 'write']);
	tool('write').click();
	flushSync();
	expect(ed.strings(['capabilities', 'mcp', 0, 'tools'])).toEqual(['fetch']);
	expect(tool('fetch').disabled).toBe(true);
	tool('write').click();
	flushSync();
	expect(tool('fetch').disabled).toBe(false);
	expect(ed.strings(['capabilities', 'mcp', 0, 'tools'])).toEqual(['fetch', 'write']);
	tool('search').click();
	flushSync();
	expect(ed.has(['capabilities', 'mcp', 0, 'tools'])).toBe(false);
});

it('ticks only the listed tools and names the listed tools the server does not offer (M7-5)', async () => {
	vi.spyOn(agentsApi, 'testMcp').mockResolvedValue(mcpTools);
	openMcp(withMcp('    - name: docs\n      url: https://docs.example.test/mcp\n      tools: [search, gone]\n'));
	click('Test connection', entry());
	await settle(() => expect(entry().querySelector('[data-mcp-tool="search"]')).not.toBeNull());
	expect(['search', 'fetch', 'write'].map((name) => tool(name).checked)).toEqual([true, false, false]);
	expect(entry().querySelector('[data-missing-tools]')?.textContent).toContain('gone');
});

it('shows a failed or rejected connection test as an alert in the entry', async () => {
	const test = vi.spyOn(agentsApi, 'testMcp').mockResolvedValueOnce({ ok: false, tools: [], error: 'connection refused' });
	openMcp(remoteDocs);
	click('Test connection', entry());
	await settle(() => expect(entry().querySelector('[role="alert"]')?.textContent).toContain('connection refused'));
	expect(entry().querySelector('[data-mcp-tool]')).toBeNull();
	test.mockRejectedValueOnce(new Error('Workspace offline'));
	click('Test connection', entry());
	await settle(() => expect(entry().querySelector('[role="alert"]')?.textContent).toContain('Workspace offline'));
});

it('never empties tools: by removing the last name the server does not offer (M7-5)', async () => {
	vi.spyOn(agentsApi, 'testMcp').mockResolvedValue(mcpTools);
	const ed = openMcp(withMcp('    - name: docs\n      url: https://docs.example.test/mcp\n      tools: [gone, lost]\n'));
	click('Test connection', entry());
	await settle(() => expect(entry().querySelector('[data-missing-tools]')).not.toBeNull());
	entry().querySelector<HTMLButtonElement>('[aria-label="Remove gone"]')!.click();
	flushSync();
	expect(ed.strings(['capabilities', 'mcp', 0, 'tools'])).toEqual(['lost']);
	expect(entry().querySelector<HTMLButtonElement>('[aria-label="Remove lost"]')!.disabled).toBe(true);
});

it('keeps a header while its value is cleared to type a new one (M7-12)', () => {
	const ed = openMcp(withMcp('    - name: docs\n      url: https://docs.example.test/mcp\n      headers:\n        Authorization: Bearer old\n'));
	const value = () => entry().querySelector<HTMLInputElement>('input[aria-label="Value of Authorization"]')!;
	type(value(), '');
	expect(ed.str(['capabilities', 'mcp', 0, 'headers', 'Authorization'])).toBe('Bearer old');
	value().dispatchEvent(new Event('blur'));
	expect(value().value).toBe('Bearer old'); // an empty field shows what the file still sends
	type(value(), 'Bearer new');
	expect(ed.str(['capabilities', 'mcp', 0, 'headers', 'Authorization'])).toBe('Bearer new');
});

// M7 5.1 - Connect on a remote server that needs sign-in (M7-10, M7-11).
const signIn = { ok: false, needsSignIn: true, tools: [], error: 'needs sign-in' };

function connectButton() {
	return [...entry().querySelectorAll<HTMLButtonElement>('button')].find((item) => item.textContent?.trim() === 'Connect');
}

function labelled(name: string) {
	const found = [...entry().querySelectorAll<HTMLInputElement>('input')]
		.find((item) => item.getAttribute('aria-label') === name || item.labels?.[0]?.textContent?.trim() === name);
	if (!found) throw new Error(`Missing input ${name}`);
	return found;
}

it('offers Connect only when the connection test says the server needs sign-in', async () => {
	const test = vi.spyOn(agentsApi, 'testMcp').mockResolvedValueOnce({ ok: false, tools: [], error: 'connection refused' });
	openMcp(remoteDocs);
	click('Test connection', entry());
	await settle(() => expect(entry().querySelector('[role="alert"]')?.textContent).toContain('connection refused'));
	expect(connectButton()).toBeUndefined();
	test.mockResolvedValueOnce(signIn);
	click('Test connection', entry());
	await settle(() => expect(connectButton()).toBeDefined());
});

it('asks for a manual client when the auth server has no registration and sends it (M7-10)', async () => {
	vi.spyOn(agentsApi, 'testMcp').mockResolvedValue(signIn);
	const connect = vi.spyOn(agentsApi, 'connectMcp').mockResolvedValueOnce({ needsClient: true })
		.mockResolvedValueOnce({ id: 'c1', authUrl: 'http://127.0.0.1:9/authorize?state=c1', needsClient: false });
	vi.spyOn(agentsApi, 'connectStatus').mockResolvedValue({ state: 'pending' });
	vi.spyOn(window, 'open').mockReturnValue(null);
	const ed = openMcp(remoteDocs);
	const text = ed.text;
	click('Test connection', entry());
	await settle(() => expect(connectButton()).toBeDefined());
	connectButton()!.click();
	flushSync();
	expect(connect).toHaveBeenCalledWith({ text, path: 'helper.yaml', server: 'docs' });
	await settle(() => labelled('Client ID'));
	type(labelled('Client ID'), 'manual-id');
	type(labelled('Client secret'), 'manual-secret');
	const submit = entry().querySelector<HTMLButtonElement>('button[type="submit"]');
	expect(submit).not.toBeNull();
	submit!.click();
	flushSync();
	await settle(() => expect(connect).toHaveBeenCalledTimes(2));
	expect(connect).toHaveBeenLastCalledWith({ text, path: 'helper.yaml', server: 'docs', clientId: 'manual-id', clientSecret: 'manual-secret' });
});

it('opens the sign-in page, polls the sign-in every second and tests again when done (M7-11)', async () => {
	vi.useFakeTimers();
	try {
		const authUrl = 'http://127.0.0.1:9/authorize?state=c1';
		const test = vi.spyOn(agentsApi, 'testMcp').mockResolvedValueOnce(signIn).mockResolvedValue(mcpTools);
		vi.spyOn(agentsApi, 'connectMcp').mockResolvedValue({ id: 'c1', authUrl, needsClient: false });
		const status = vi.spyOn(agentsApi, 'connectStatus').mockResolvedValueOnce({ state: 'pending' }).mockResolvedValue({ state: 'done' });
		const open = vi.spyOn(window, 'open').mockReturnValue(null);
		openMcp(remoteDocs);
		click('Test connection', entry());
		await settle(() => expect(connectButton()).toBeDefined());
		connectButton()!.click();
		flushSync();
		await settle(() => expect(open).toHaveBeenCalledWith(authUrl, '_blank', 'noopener'));
		const link = [...entry().querySelectorAll<HTMLAnchorElement>('a')].find((item) => item.textContent?.trim() === 'Open the sign-in page');
		expect(link?.getAttribute('href')).toBe(authUrl);
		await vi.advanceTimersByTimeAsync(1000);
		expect(status).toHaveBeenCalledWith('c1');
		await vi.advanceTimersByTimeAsync(1000);
		await settle(() => expect(test).toHaveBeenCalledTimes(2));
		await settle(() => expect(entry().textContent).toContain('Connected over streamable'));
	} finally {
		vi.useRealTimers();
	}
});

it('shows a failed sign-in as an alert in the entry (M7-11)', async () => {
	vi.useFakeTimers();
	try {
		vi.spyOn(agentsApi, 'testMcp').mockResolvedValue(signIn);
		vi.spyOn(agentsApi, 'connectMcp').mockResolvedValue({ id: 'c1', authUrl: 'http://127.0.0.1:9/authorize', needsClient: false });
		vi.spyOn(agentsApi, 'connectStatus').mockResolvedValue({ state: 'error', error: 'access_denied by the user' });
		vi.spyOn(window, 'open').mockReturnValue(null);
		openMcp(remoteDocs);
		click('Test connection', entry());
		await settle(() => expect(connectButton()).toBeDefined());
		connectButton()!.click();
		flushSync();
		await vi.advanceTimersByTimeAsync(1000);
		await settle(() => expect([...entry().querySelectorAll('[role="alert"]')].map((item) => item.textContent).join(' ')).toContain('access_denied by the user'));
	} finally {
		vi.useRealTimers();
	}
});

// M7 5 - "Needs sign-in" on the agent: the workbench opens on MCP and tests the remote servers (M7-11).
const twoServers = withMcp('    - name: local\n      command: x\n    - name: docs\n      url: https://mcp.example.com/mcp\n');

it('with mcpSignIn opens the MCP tab and tests only the remote servers, offering Connect (M7-11)', async () => {
	const test = vi.spyOn(agentsApi, 'testMcp').mockResolvedValue(signIn);
	const ed = new Draft('helper.yaml', twoServers);
	component = createClassComponent({ component: AgentSetup, target: document.body, props: { ed, section: 'tools', onerrors, mcpSignIn: true } });
	flushSync();
	const selected = document.querySelector('[data-section="tools"] [role="tab"][aria-selected="true"]');
	expect(selected?.textContent?.trim()).toBe('MCP');
	await vi.waitFor(() => expect(test).toHaveBeenCalledTimes(1));
	expect(test).toHaveBeenCalledWith(expect.objectContaining({ server: 'docs' }));
	await vi.waitFor(() => {
		flushSync();
		const docs = document.querySelector<HTMLElement>('[data-path="capabilities.mcp[1]"]')!;
		expect([...docs.querySelectorAll('button')].some((b) => b.textContent?.trim() === 'Connect')).toBe(true);
	});
	expect(test).toHaveBeenCalledTimes(1);
});

it('without mcpSignIn does not test any server on mount', async () => {
	const test = vi.spyOn(agentsApi, 'testMcp').mockResolvedValue(signIn);
	setup('tools', twoServers);
	await Promise.resolve();
	flushSync();
	expect(test).not.toHaveBeenCalled();
});
