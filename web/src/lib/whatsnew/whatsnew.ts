// What's new: the user notes of WHATSNEW.md, bundled at build time, and which of
// its sections the console has not shown yet (M8-18, M8-19, M8-21).

import { read, write } from '../storage.ts';
import raw from '../../../../WHATSNEW.md?raw';

export const WHATSNEW: string = raw;

export type Section = { version: string; body: string };

const SEEN = 'mani.whatsnew.seen';

// Sections in file order; the text before the first "## " is the file's intro.
export function parse(text: string): Section[] {
	return text
		.split(/^## /m)
		.slice(1)
		.map((part) => {
			const nl = part.indexOf('\n');
			const head = nl < 0 ? part : part.slice(0, nl);
			return { version: head.trim(), body: nl < 0 ? '' : part.slice(nl + 1).trim() };
		});
}

// A release version: X.Y.Z as goreleaser writes it, or vX.Y.Z from `go install`.
// Dev builds and anything else are not.
export function isRelease(v: string): boolean {
	return /^v?\d+\.\d+\.\d+$/.test(v);
}

const bare = (v: string) => v.replace(/^v/, '');

function compare(a: string, b: string): number {
	const x = bare(a).split('.').map(Number);
	const y = bare(b).split('.').map(Number);
	return x[0] - y[0] || x[1] - y[1] || x[2] - y[2];
}

// The sections to show on opening: the releases after the last one seen, up to
// the one in use, newest first. Nothing for a dev build or a version without notes.
export function sectionsToShow(text: string, current: string, seen: string | null): Section[] {
	if (!isRelease(current)) return [];
	const all = parse(text);
	const own = all.find((s) => s.version === bare(current));
	if (!own) return [];
	if (seen === null || !isRelease(seen)) return [own];
	return all
		.filter((s) => isRelease(s.version) && compare(s.version, seen) > 0 && compare(s.version, current) <= 0)
		.sort((a, b) => compare(b.version, a.version));
}

export function getSeen(): string | null {
	return read(SEEN);
}

export function setSeen(v: string) {
	write(SEEN, v);
}

// M8-20: the section of the version in use, for the footer button; Unreleased on a dev build.
export function currentSection(text: string, current: string): Section[] {
	const want = isRelease(current) ? bare(current) : 'Unreleased';
	return parse(text).filter((s) => s.version === want);
}
