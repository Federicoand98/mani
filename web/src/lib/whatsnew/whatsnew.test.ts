import { beforeEach, describe, expect, it } from 'vitest';
import { WHATSNEW, currentSection, getSeen, isRelease, parse, sectionsToShow, setSeen } from './whatsnew.ts';

const TEXT = `# What's new

What changed for you in each release.

## Unreleased

- Something in progress

## 0.10.0

- Ten

## 0.9.0

- Nine
- Nine bis

## 0.3.0

- Three
`;

const versions = (text: string, current: string, seen: string | null) =>
	sectionsToShow(text, current, seen).map((s) => s.version);

beforeEach(() => {
	localStorage.clear();
});

describe('parse', () => {
	it('returns the sections in file order, ignoring the text before the first heading', () => {
		expect(parse(TEXT)).toEqual([
			{ version: 'Unreleased', body: '- Something in progress' },
			{ version: '0.10.0', body: '- Ten' },
			{ version: '0.9.0', body: '- Nine\n- Nine bis' },
			{ version: '0.3.0', body: '- Three' }
		]);
	});

	it('parses the repo WHATSNEW.md with Unreleased first', () => {
		expect(parse(WHATSNEW)[0].version).toBe('Unreleased');
	});
});

describe('isRelease', () => {
	it('accepts only X.Y.Z of digits, with an optional leading v (go install)', () => {
		for (const v of ['0.2.0', '1.10.3', 'v0.2.0']) expect(isRelease(v), v).toBe(true);
		for (const v of ['Unreleased', 'dev', '(devel)', 'unknown', 'vv0.2.0', 'V0.2.0', '0.2', '0.2.0-rc1', 'test', ''])
			expect(isRelease(v), v).toBe(false);
	});
});

describe('sectionsToShow', () => {
	it('shows nothing on a dev build', () => {
		expect(versions(TEXT, 'dev', null)).toEqual([]);
		expect(versions(TEXT, '(devel)', '0.3.0')).toEqual([]);
	});

	it('shows nothing when the current version has no section', () => {
		expect(versions(TEXT, '0.11.0', '0.3.0')).toEqual([]);
	});

	it('shows only the current section on first open', () => {
		expect(versions(TEXT, '0.10.0', null)).toEqual(['0.10.0']);
	});

	it('treats a garbage seen value like first open', () => {
		expect(versions(TEXT, '0.10.0', 'purple')).toEqual(['0.10.0']);
	});

	it('shows every release after seen up to current, newest first, by numeric order', () => {
		expect(versions(TEXT, '0.10.0', '0.9.0')).toEqual(['0.10.0']);
		expect(versions(TEXT, '0.10.0', '0.3.0')).toEqual(['0.10.0', '0.9.0']);
		expect(versions(TEXT, '0.9.0', '0.2.0')).toEqual(['0.9.0', '0.3.0']);
	});

	it('matches a version with a leading v to its section', () => {
		expect(versions(TEXT, 'v0.10.0', null)).toEqual(['0.10.0']);
		expect(versions(TEXT, 'v0.10.0', 'v0.3.0')).toEqual(['0.10.0', '0.9.0']);
		expect(versions(TEXT, 'v0.10.0', '0.10.0')).toEqual([]);
	});

	it('shows nothing when seen is current or newer (downgrade)', () => {
		expect(versions(TEXT, '0.9.0', '0.9.0')).toEqual([]);
		expect(versions(TEXT, '0.9.0', '0.10.0')).toEqual([]);
	});
});

describe('currentSection (M8-20)', () => {
	const of = (current: string) => currentSection(TEXT, current).map((s) => s.version);

	it('is the section of the release in use, with or without v, whatever was seen', () => {
		setSeen('0.10.0');
		expect(of('0.9.0')).toEqual(['0.9.0']);
		expect(of('v0.10.0')).toEqual(['0.10.0']);
	});

	it('is Unreleased on a dev build', () => {
		expect(of('dev')).toEqual(['Unreleased']);
		expect(of('(devel)')).toEqual(['Unreleased']);
	});

	it('is nothing for a release without notes', () => {
		expect(of('0.11.0')).toEqual([]);
	});
});

describe('seen', () => {
	it('is null until set and persists under mani.whatsnew.seen', () => {
		expect(getSeen()).toBeNull();
		setSeen('0.9.0');
		expect(getSeen()).toBe('0.9.0');
		expect(localStorage.getItem('mani.whatsnew.seen')).toBe('0.9.0');
	});
});
