// Window tests: they start the real SwiftGet.exe and a fake website, then a
// robot clicks through the window. Run with:  npm run e2e
import { defineConfig } from '@playwright/test';

// The test browser lives on D: (shared with other projects).
process.env.PLAYWRIGHT_BROWSERS_PATH ||= 'D:/Tools/playwright-browsers';

export default defineConfig({
  testDir: 'e2e',
  timeout: 180_000,
  workers: 1,
  fullyParallel: false,
  reporter: [['list']],
});
