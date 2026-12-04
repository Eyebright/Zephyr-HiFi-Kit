const { defineConfig, devices } = require('@playwright/test');
const crypto = require('node:crypto');
const path = require('node:path');
const os = require('node:os');
const { REMOTE_HOST } = require('./lib/harness');

const PORT = Number(process.env.E2E_PORT || 18080);
const BASE_URL = `http://127.0.0.1:${PORT}`;

if (process.env.DEBUG || process.env.PWDEBUG) {
  throw new Error('Unset DEBUG and PWDEBUG so E2E credentials cannot enter protocol logs.');
}

// The runner owns the credentials so every worker inherits the same values: a
// reloaded config must never roll a second password the running server has not
// seen. They are handed to the server through webServer.env and are never
// written to disk or logged.
process.env.E2E_ADMIN_NAME = process.env.E2E_ADMIN_NAME || 'E2E Admin';
process.env.E2E_ADMIN_PASSWORD =
  process.env.E2E_ADMIN_PASSWORD || crypto.randomBytes(24).toString('hex');
process.env.E2E_NODE_ALIAS = process.env.E2E_NODE_ALIAS || 'E2E Terminal';
process.env.E2E_PLAYLIST_NAME = process.env.E2E_PLAYLIST_NAME || 'E2E Mix';
process.env.E2E_PORT = String(PORT);
process.env.E2E_CONTROL_DIR = process.env.E2E_CONTROL_DIR ||
  path.join(os.tmpdir(), `zephyr-e2e-${crypto.randomUUID()}`).replace(/\\/g, '/');

module.exports = defineConfig({
  testDir: __dirname,
  testMatch: '**/*.spec.js',
  globalSetup: require.resolve('./global-setup.js'),
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  timeout: 90_000,
  expect: { timeout: 15_000 },
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : [['list']],
  outputDir: 'test-results',
  use: {
    baseURL: BASE_URL,
    ignoreHTTPSErrors: true,
    trace: 'retain-on-failure',
    video: 'retain-on-failure',
    screenshot: 'only-on-failure',
    actionTimeout: 20_000,
    navigationTimeout: 30_000,
  },
  projects: [{
    name: 'chromium',
    use: {
      ...devices['Desktop Chrome'],
      // The specs that need the server to read them as a remote client reach it
      // under this name; the browser keeps the connection on this machine.
      launchOptions: { args: [`--host-resolver-rules=MAP ${REMOTE_HOST} 127.0.0.1`] },
    },
  }],
  webServer: {
    command: 'sh scripts/e2e-server.sh',
    cwd: path.resolve(__dirname, '..'),
    url: `${BASE_URL}/api/v1/health`,
    reuseExistingServer: false,
    gracefulShutdown: { signal: 'SIGTERM', timeout: 15_000 },
    timeout: 240_000,
    stdout: 'pipe',
    stderr: 'pipe',
    env: {
      E2E_ADMIN_NAME: process.env.E2E_ADMIN_NAME,
      E2E_ADMIN_PASSWORD: process.env.E2E_ADMIN_PASSWORD,
      E2E_NODE_ALIAS: process.env.E2E_NODE_ALIAS,
      E2E_PLAYLIST_NAME: process.env.E2E_PLAYLIST_NAME,
      E2E_PORT: process.env.E2E_PORT,
      E2E_CONTROL_DIR: process.env.E2E_CONTROL_DIR,
    },
  },
});
