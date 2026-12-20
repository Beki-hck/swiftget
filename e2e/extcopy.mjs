// A copy of the Chrome extension for the tests that knows only the test port,
// so it can never reach a SwiftGet that is really running on this computer.
import fs from 'node:fs';
import path from 'node:path';

const ROOT = path.resolve(import.meta.dirname, '..');

export function testExtension(work, port) {
  const dir = path.join(work, 'extension');
  fs.cpSync(path.join(ROOT, 'extension'), dir, { recursive: true });
  const bg = path.join(dir, 'background.js');
  const old = fs.readFileSync(bg, 'utf8');
  const now = old.replace('const PORTS = [7810, 17810, 27810];', `const PORTS = [${port}];`);
  if (now === old) throw new Error('the ports in background.js were not found');
  fs.writeFileSync(bg, now);
  return dir;
}
