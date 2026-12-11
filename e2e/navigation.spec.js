const { test, expect } = require('@playwright/test');
const { PLAYLIST_NAME, TRACK_TITLES, openConsole } = require('./lib/harness');

test('the sidebar moves between overview, library, playlists and settings', async ({ page }) => {
  await openConsole(page);

  await expect(page.locator('#nav [data-act="nav"][data-view="overview"]')).toHaveAttribute('aria-current', 'page');
  await expect(page.locator('#ov-greeting')).toHaveText(/\S/);

  const libraryToggle = page.locator('#nav [data-act="xp-library-toggle"]');
  await expect(libraryToggle).toHaveAttribute('aria-expanded', 'true');
  await libraryToggle.click();
  await expect(libraryToggle).toHaveAttribute('aria-expanded', 'false');
  await expect(page.locator('#sidebar-library')).toBeHidden();
  await libraryToggle.click();
  await expect(libraryToggle).toHaveAttribute('aria-expanded', 'true');
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  await expect(page.locator('#lb-header h1')).toBeVisible();
  const albums = page.locator('#nav [data-act="xp-lib-tab"][data-tab="albums"]');
  await expect(albums).toBeVisible();
  await expect(albums).toHaveAttribute('aria-current', 'page');

  const tracks = page.locator('#nav [data-act="xp-lib-tab"][data-tab="tracks"]');
  await tracks.click();
  await expect(tracks).toHaveAttribute('aria-current', 'page');
  await expect(albums).not.toHaveAttribute('aria-current', 'page');
  await expect(page.locator('#lb-body')).toBeVisible();

  // The two auxiliary tabs sit outside the category list.
  const favorites = page.locator('#nav [data-act="xp-lib-tab"][data-tab="favorites"]');
  await favorites.click();
  await expect(favorites).toHaveAttribute('aria-current', 'page');
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');

  // Playlists live in their own group; the seeded one carries its track count.
  const playlistsToggle = page.locator('#nav [data-act="xp-playlists-toggle"]');
  await expect(playlistsToggle).toHaveAttribute('aria-expanded', 'true');
  await playlistsToggle.click();
  await expect(page.locator('#sidebar-playlists')).toBeHidden();
  await playlistsToggle.click();
  await expect(playlistsToggle).toHaveAttribute('aria-expanded', 'true');
  const entry = page.locator('#sidebar-playlists [data-act="xp-open-playlist"]', { hasText: PLAYLIST_NAME });
  await expect(entry).toBeVisible();
  await expect(entry.locator('.xp-pl-count')).toHaveText('3');

  await entry.click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'library');
  await expect(page.locator('#pl-page-name')).toHaveText(PLAYLIST_NAME);
  await expect(page.locator('#lb-body .q-row')).toHaveCount(3);
  for (const title of TRACK_TITLES) {
    await expect(page.locator('#lb-body .q-row .q-title', { hasText: title })).toHaveCount(1);
  }

  await page.locator('#nav [data-act="nav"][data-view="overview"]').click();
  await expect(page.locator('#view')).toHaveAttribute('data-view', 'overview');

  await page.locator('#xp-account > summary').click();
  await page.locator('#xp-account [data-act="settings-open"]').click();
  await expect(page.locator('#settings-page')).toBeVisible();
  await expect(page.locator('#settings-page h1')).toHaveText('设置');
});
