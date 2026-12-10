/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

export function selectApplication(env) {
  return env.VITE_ZTAPI_ADMIN_APP === 'true' ? 'admin' : 'legacy';
}

export function createBuildTarget(env) {
  const application = selectApplication(env);

  return {
    application,
    entry:
      application === 'admin'
        ? './src/ztapi/admin-entry.jsx'
        : './src/index.jsx',
    cleanDistPath: true,
  };
}

export const adminTitle = 'ZTAPI 管理后台';

const adminReleaseStamp = (env) => String(env.VITE_REACT_APP_VERSION || '')
  .replace(/[^A-Za-z0-9_-]/g, '')
  .slice(0, 12);

export function createAdminBranding(env) {
  if (selectApplication(env) !== 'admin') return undefined;
  return {
    template: './admin.html',
    faviconPath: `static/media/ztapi-favicon.${adminReleaseStamp(env) || 'admin'}.png`,
  };
}

export function createAdminFilenameConfig(env, isProduction) {
  if (selectApplication(env) !== 'admin' || !isProduction) {
    return undefined;
  }

  const release = adminReleaseStamp(env);
  if (!release) {
    return undefined;
  }

  return {
    js: `[name].${release}.[contenthash:10].js`,
    css: `[name].${release}.[contenthash:10].css`,
  };
}
