const { request } = require('@playwright/test');
const fs = require('node:fs/promises');
const path = require('node:path');

const PORT = Number(process.env.E2E_PORT || 18080);
const BASE_URL = `http://127.0.0.1:${PORT}`;
const NODE_ALIAS = process.env.E2E_NODE_ALIAS || 'E2E Terminal';
const PLAYLIST_NAME = process.env.E2E_PLAYLIST_NAME || 'E2E Mix';
const TRACK_TITLES = ['Aurora', 'Borealis', 'Cirrus'];
const READY_TIMEOUT_MS = 120_000;

// scripts/e2e-server.sh seeds after the health endpoint starts answering, so the
// specs must not begin until the seeded rows exist. The playlist is created last,
// which makes it the marker that every earlier seed step has already landed.
// Everything checked here is reachable from loopback without a session.
async function seedProblem(ctx) {
  const tracks = await ctx.get('/api/v1/tracks');
  if (!tracks.ok()) return `tracks: HTTP ${tracks.status()}`;
  const titles = new Set((await tracks.json()).map(track => track.title));
  for (const title of TRACK_TITLES) if (!titles.has(title)) return `track ${title} is not indexed`;

  const nodes = await ctx.get('/api/v1/nodes');
  if (!nodes.ok()) return `nodes: HTTP ${nodes.status()}`;
  if (!(await nodes.json()).some(node => node.alias === NODE_ALIAS)) return `terminal ${NODE_ALIAS} is not registered`;

  const playlists = await ctx.get('/api/v1/playlists');
  if (!playlists.ok()) return `playlists: HTTP ${playlists.status()}`;
  const playlist = (await playlists.json()).find(item => item.name === PLAYLIST_NAME);
  if (!playlist) return `playlist ${PLAYLIST_NAME} is missing`;
  if (playlist.count !== TRACK_TITLES.length) return `playlist holds ${playlist.count} tracks`;
  return '';
}

async function stopServer() {
  const control = process.env.E2E_CONTROL_DIR;
  try {
    await fs.writeFile(path.join(control, 'stop'), '');
  } catch (error) {
    if (error.code === 'ENOENT') return;
    throw error;
  }
  const deadline = Date.now() + 15_000;
  while (Date.now() < deadline) {
    try {
      await fs.access(control);
    } catch (error) {
      if (error.code === 'ENOENT') return;
      throw error;
    }
    await new Promise(resolve => setTimeout(resolve, 100));
  }
  throw new Error('e2e server did not clean its temporary data and keyring');
}

module.exports = async () => {
  const ctx = await request.newContext({
    baseURL: BASE_URL,
    extraHTTPHeaders: { Origin: BASE_URL },
  });
  const deadline = Date.now() + READY_TIMEOUT_MS;
  let problem = 'server did not answer';
  try {
    for (;;) {
      try {
        problem = await seedProblem(ctx);
      } catch (error) {
        problem = error.message;
      }
      if (!problem) return stopServer;
      if (Date.now() > deadline) throw new Error(`e2e seed never became ready: ${problem}`);
      await new Promise(resolve => setTimeout(resolve, 500));
    }
  } catch (error) {
    await stopServer();
    throw error;
  } finally {
    await ctx.dispose();
  }
};
