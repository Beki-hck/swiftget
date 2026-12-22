// Window tests: they start the real SwiftGet.exe and a fake website, then a
// robot clicks through the window. Run with:  npm run e2e
import net from 'node:net';
import { defineConfig } from '@playwright/test';

// The test browser lives on D: (shared with other projects).
process.env.PLAYWRIGHT_BROWSERS_PATH ||= 'D:/Tools/playwright-browsers';

// Windows keeps some ports for itself, and others after each restart (19 Dec:
// the fake website could not start). So each port is the first of these that is
// free. Set once here; the test programs get them through the environment.
const free = (port) => new Promise((ok) => {
  const s = net.createServer();
  s.once('error', () => ok(false));
  s.listen(port, '127.0.0.1', () => s.close(() => ok(true)));
});
for (const [name, first] of Object.entries({ SITE: 8765, APP_UI: 7790, CATCH: 7791, EXT_UI: 7792, AUTO_UI: 7793, FTP: 8721, ROBUST_UI: 7794 })) {
  const key = 'SWIFTGET_PORT_' + name;
  for (const p of [first, first + 10000, first + 20000, first + 30000]) {
    if (process.env[key]) break;
    if (await free(p)) process.env[key] = String(p);
  }
  if (!process.env[key]) throw new Error('no free port for ' + name);
}

export default defineConfig({
  testDir: 'e2e',
  timeout: 180_000,
  workers: 1,
  fullyParallel: false,
  reporter: [['list']],
});
