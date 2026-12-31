/**
 * Personal fork: one HTML file with every manager feature, served by the manager at
 * /management.html. Upstream's own single file is Panel Lite, which leaves them out,
 * and its Full Web build only runs behind the hosted mode's routing.
 */
import { defineConfig, mergeConfig, type UserConfig } from 'vite';
import base from './vite.config';

export default defineConfig((env) =>
  mergeConfig(
    // Upstream keeps the full manager API only for its tests.
    (base as (env: { mode: string; command: string }) => UserConfig)({ ...env, mode: 'test' }),
    { build: { outDir: 'dist/manager' } }
  )
);
