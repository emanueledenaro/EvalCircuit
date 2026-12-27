import { defineConfig } from '@playwright/test';

const PORT = 4173;

// Runs the real program, not the Vite dev server: the browser must meet the same headers and the same engine.
export default defineConfig({
  testDir: './tests',
  testMatch: '*.e2e.ts',
  forbidOnly: Boolean(process.env.CI),
  reporter: 'list',
  use: { baseURL: `http://127.0.0.1:${PORT}`, locale: 'it-IT', trace: 'retain-on-failure' },
  webServer: {
    command: `${process.env.EVALCIRCUIT_BIN || 'go run ./cmd/evalcircuit'} serve --listen 127.0.0.1:${PORT} --ui ui/dist`,
    cwd: '..',
    url: `http://127.0.0.1:${PORT}/healthz`,
    timeout: 180_000,
    reuseExistingServer: false,
  },
});
