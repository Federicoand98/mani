import { m } from './messages/en.ts';

/** The last segment of a folder path of any system; the path itself for a root. */
export const baseName = (path: string) => path.split(/[\\/]/).filter(Boolean).at(-1) ?? path;

/** How the console calls a folder: Home has a name of its own. */
export const folderName = (path: string, home = '') => (home && path === home ? m.folders.home : baseName(path));

/** Starts again on the active folder: nothing of the previous one stays in the page. */
export const reloadConsole = () => location.assign('/');
