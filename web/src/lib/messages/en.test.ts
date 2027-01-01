import { expect, it } from 'vitest';
import { en } from './en.ts';

// M6.5-9: page headers are the title alone, and text that M6 made false is gone.
it('has no page subtitles and no superseded text', () => {
	for (const [page, strings] of Object.entries(en)) expect(Object.keys(strings), page).not.toContain('subtitle');
	expect(en.chat.helloBody).not.toContain('come later');
	expect(en.settings).not.toHaveProperty('languageHelp');
});
