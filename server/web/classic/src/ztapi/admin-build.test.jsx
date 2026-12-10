import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import {
  createAdminBranding,
  createAdminFilenameConfig,
  createBuildTarget,
  selectApplication,
} from './applicationSelection.js';

it('selects the ZTAPI admin application in admin builds', () => {
  expect(selectApplication({ VITE_ZTAPI_ADMIN_APP: 'true' })).toBe('admin');
});

it('selects an admin-only branded document and a release-stamped favicon', () => {
  const env = { VITE_ZTAPI_ADMIN_APP: 'true', VITE_REACT_APP_VERSION: '3a216adfe005c793b63459e4ffbabfa279b93d28' };
  const branding = createAdminBranding(env);
  const template = readFileSync(resolve(branding.template), 'utf8');
  expect(template).toContain('<title>ZTAPI 管理后台</title>');
  expect(template).not.toMatch(/New API|new-api|\/logo\.png|favicon\.ico/);
  expect(branding.faviconPath).toBe('static/media/ztapi-favicon.3a216adfe005.png');
  expect(createAdminBranding({})).toBeUndefined();
});

it('keeps the legacy application as the default build target', () => {
  expect(selectApplication({})).toBe('legacy');
});

it('uses an isolated entry and cleans stale output for admin builds', () => {
  expect(createBuildTarget({ VITE_ZTAPI_ADMIN_APP: 'true' })).toEqual({
    application: 'admin',
    entry: './src/ztapi/admin-entry.jsx',
    cleanDistPath: true,
  });
});

it('includes the release identifier in production administration assets', () => {
  expect(
    createAdminFilenameConfig(
      {
        VITE_ZTAPI_ADMIN_APP: 'true',
        VITE_REACT_APP_VERSION: '617040c79540b2d7022bd78001e6a65e7a9d156b',
      },
      true,
    ),
  ).toEqual({
    js: '[name].617040c79540.[contenthash:10].js',
    css: '[name].617040c79540.[contenthash:10].css',
  });
});
