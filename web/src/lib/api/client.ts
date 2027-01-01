import type {
	ActiveFolder,
	AgentFile,
	ApprovalDecision,
	ApprovalList,
	AgentList,
	AgentWrite,
	APIError,
	CheckResult,
	MCPConnectInput,
	MCPConnectResult,
	MCPConnectStatus,
	MCPTestInput,
	MCPTestResult,
	SecretInput,
	SecretList,
	Draft,
	TemplateList,
	FolderList,
	NativeFolderResult,
	OpenFolder,
	Conversation,
	ConversationInput,
	ConversationList,
	DeviceStart,
	DeviceStatus,
	Health,
	ModelList,
	ModelLimits,
	NoteFile,
	NotesList,
	NoteWrite,
	Settings,
	Provider,
	ProviderInput,
	ProviderList,
	RunDetail,
	RunList,
	ScheduleList,
	TestResult
} from './types.ts';

/** status is 0 when mani did not answer at all. */
export class ApiError extends Error {
	constructor(
		readonly status: number,
		message: string
	) {
		super(message);
		this.name = 'ApiError';
	}
}

// The folder this page was loaded for: mani refuses the request (412) once
// another one is active, so a tab left behind cannot change the wrong files.
let pageFolder = '';
export const setPageFolder = (dir: string) => (pageFolder = dir);
/** The same for a WebSocket, which cannot send headers. */
export const folderQuery = () => (pageFolder ? '?folder=' + encodeURIComponent(pageFolder) : '');

function headers(body: unknown): Record<string, string> {
	const h: Record<string, string> = {};
	if (body !== undefined) h['Content-Type'] = 'application/json';
	if (pageFolder) h['X-Mani-Folder'] = encodeURIComponent(pageFolder);
	return h;
}

export async function call<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
	let res: Response;
	try {
		res = await fetch('/api' + path, {
			method,
			signal,
			credentials: 'same-origin',
			headers: headers(body),
			body: body === undefined ? undefined : JSON.stringify(body)
		});
	} catch (e) {
		if (signal?.aborted) throw e;
		throw new ApiError(0, "mani isn't answering");
	}
	let data: unknown = null;
	try {
		data = await res.json();
	} catch {
		// an empty or non-JSON body: the status says enough
	}
	if (!res.ok) {
		const msg = (data as APIError | null)?.error ?? `${res.status} ${res.statusText}`;
		throw new ApiError(res.status, msg);
	}
	return data as T;
}

const p = (name: string) => '/providers/' + encodeURIComponent(name);

export const api = {
	health: () => call<Health>('GET', '/health'),
	settings: () => call<Settings>('GET', '/settings'),
	saveSettings: (input: Settings) => call<Settings>('PUT', '/settings', input),
	providers: () => call<ProviderList>('GET', '/providers'),
	saveProvider: (name: string, input: ProviderInput) => call<Provider>('PUT', p(name), input),
	removeProvider: (name: string) => call<Provider>('DELETE', p(name)),
	testProvider: (name: string, input: ProviderInput) => call<TestResult>('POST', p(name) + '/test', input),
	models: (name: string) => call<ModelList>('GET', p(name) + '/models'),
	modelLimits: (name: string, model: string) => call<ModelLimits>('POST', p(name) + '/model-limits', { model }),
	deviceStart: () => call<DeviceStart>('POST', '/providers/copilot/device'),
	deviceStatus: () => call<DeviceStatus>('GET', '/providers/copilot/device'),
	conversations: () => call<ConversationList>('GET', '/conversations'),
	conversation: (id: string) => call<Conversation>('GET', c(id)),
	createConversation: (input: ConversationInput) => call<Conversation>('POST', '/conversations', input),
	updateConversation: (id: string, input: ConversationInput) => call<Conversation>('PATCH', c(id), input),
	deleteConversation: (id: string) => call<null>('DELETE', c(id))
};

const a = (path: string) => '/agents/file/' + path.split('/').map(encodeURIComponent).join('/');

export const agentsApi = {
	list: () => call<AgentList>('GET', '/agents'),
	/** The included assistant, as the file that would replace it. */
	assistant: () => call<AgentFile>('GET', '/assistant'),
	get: (path: string) => call<AgentFile>('GET', a(path)),
	save: (path: string, body: AgentWrite) => call<AgentFile>('PUT', a(path), body),
	create: (path: string, text: string) => call<AgentFile>('POST', a(path), { text }),
	remove: (path: string) => call<null>('DELETE', a(path)),
	check: (text: string, path: string) => call<CheckResult>('POST', '/agents/check', { text, path }),
	testMcp: (input: MCPTestInput) => call<MCPTestResult>('POST', '/mcp/test', input),
	connectMcp: (input: MCPConnectInput) => call<MCPConnectResult>('POST', '/mcp/connect', input),
	connectStatus: (id: string) => call<MCPConnectStatus>('GET', '/mcp/connect/' + encodeURIComponent(id)),
	folders: (path: string) => call<FolderList>('GET', '/folders?path=' + encodeURIComponent(path)),
	pickFolder: (path: string, signal?: AbortSignal) => call<NativeFolderResult>('POST', '/folders/pick', { path }, signal),
	templates: () => call<TemplateList>('GET', '/templates'),
	draft: (text: string, folder: string, path = '') => call<Draft>('POST', '/drafts', { text, folder, path }),
	endDraft: (id: string) => call<null>('DELETE', '/drafts/' + encodeURIComponent(id))
};

// The agent's path is one segment, as in schedulesApi.
const n = (agent: string, name?: string) =>
	'/notes/' + encodeURIComponent(agent) + (name === undefined ? '' : '/' + encodeURIComponent(name));

export const notesApi = {
	list: (agent: string) => call<NotesList>('GET', n(agent)),
	get: (agent: string, name: string) => call<NoteFile>('GET', n(agent, name)),
	/** 409 when the note changed since body.version, 404 when it is gone. */
	save: (agent: string, name: string, body: NoteWrite) => call<NoteFile>('PUT', n(agent, name), body),
	remove: (agent: string, name: string) => call<null>('DELETE', n(agent, name))
};

export const foldersApi = {
	active: () => call<ActiveFolder>('GET', '/folders/active'),
	/** Whether the folder would open, without opening it. */
	check: (path: string) => call<ActiveFolder>('POST', '/folders/open', { path, check: true } satisfies OpenFolder),
	open: (path: string) => call<ActiveFolder>('POST', '/folders/open', { path } satisfies OpenFolder),
	dismiss: () => call<null>('POST', '/folders/dismiss')
};

const c = (id: string) => '/conversations/' + encodeURIComponent(id);

export const runsApi = {
	/** query comes from apiQuery in #lib/runs/runs.ts. */
	list: (query: string, signal?: AbortSignal) => call<RunList>('GET', '/runs' + query, undefined, signal),
	get: (id: string, after = -1, signal?: AbortSignal) =>
		call<RunDetail>('GET', '/runs/' + encodeURIComponent(id) + (after >= 0 ? '?after=' + after : ''), undefined, signal)
};

// The agent's path is one segment: the server decodes %2F inside it.
const sc = (path: string) => '/schedules/' + encodeURIComponent(path);
export const schedulesApi = {
	list: (signal?: AbortSignal) => call<ScheduleList>('GET', '/schedules', undefined, signal),
	pause: (path: string) => call<null>('POST', sc(path) + '/pause'),
	resume: (path: string) => call<null>('POST', sc(path) + '/resume'),
	runNow: (path: string, trigger: string) =>
		call<null>('POST', sc(path) + '/' + encodeURIComponent(trigger) + '/run')
};

const sec = (name: string) => '/secrets/' + encodeURIComponent(name);
export const secretsApi = {
	list: () => call<SecretList>('GET', '/secrets'),
	set: (name: string, value: string) => call<null>('PUT', sec(name), { value } satisfies SecretInput),
	remove: (name: string) => call<null>('DELETE', sec(name))
};

export const approvalsApi = {
	list: (signal?: AbortSignal) => call<ApprovalList>('GET', '/approvals', undefined, signal),
	decide: (id: string, decision: ApprovalDecision['decision']) =>
		call<null>('POST', '/approvals/' + encodeURIComponent(id), { decision } satisfies ApprovalDecision)
};
