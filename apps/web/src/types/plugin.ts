export type PluginConfigFieldType =
  | 'string'
  | 'number'
  | 'integer'
  | 'boolean'
  | 'enum'
  | 'array'
  | 'object';

export interface PluginConfigField {
  name: string;
  type: PluginConfigFieldType | string;
  enumValues: string[];
  description: string;
  defaultValue?: unknown;
}

export type PluginConfigObject = Record<string, unknown>;

export interface PluginMetadata {
  name: string;
  version: string;
  author: string;
  githubRepository: string;
  logo: string;
  configFields: PluginConfigField[];
  credentialProvider?: string;
}

export interface PluginMenu {
  path: string;
  menu: string;
  description: string;
}

export interface PluginManagementRoute {
  method: string;
  path: string;
}

export interface PluginLocaleEntry {
  name?: string;
  description?: string;
}

export interface PluginExtensionUiConfig {
  nativeKit?: boolean;
  shell?: 'full-bleed' | 'contained';
}

export interface PluginExtensionOAuthMeta {
  flow?: 'browser' | 'device';
  region?: string;
  supportsCallback?: boolean;
  description?: string | Record<string, string>;
  callbackHint?: string | Record<string, string>;
  callbackPlaceholder?: string | Record<string, string>;
}

export interface PluginExtensionProviderMeta {
  name?: string;
  locales?: Record<string, PluginLocaleEntry>;
  logo?: string;
  logoDark?: string;
  oauth?: PluginExtensionOAuthMeta;
}

export interface PluginExtensionDrawerTab {
  id: string;
  target: 'account-detail';
  providers: string[];
  label: string | Record<string, string>;
  entry: string;
  order: number;
}

export interface PluginExtensionManifest {
  schemaVersion: 1;
  ui?: PluginExtensionUiConfig;
  locales?: Record<string, PluginLocaleEntry>;
  providers?: Record<string, PluginExtensionProviderMeta>;
  drawerTabs?: PluginExtensionDrawerTab[];
}

export type PluginExtensionManifestFetchResult =
  | { status: 'ok'; manifest: PluginExtensionManifest }
  | { status: 'absent' }
  | { status: 'generation_mismatch' }
  | { status: 'unauthorized'; httpStatus: number }
  | { status: 'error' };

export interface PluginOAuthProviderEntry {
  identifier: string;
  name?: string;
  logo?: string;
  logoDark?: string;
  credentialProvider?: string;
  flow?: 'browser' | 'device';
  supportsCallback?: boolean;
  region?: string;
  description?: string;
  callbackHint?: string;
  callbackPlaceholder?: string;
}

export interface PluginListEntry {
  /** Missing or malformed wire values, before display defaults are applied. */
  unavailable?: string[];
  id: string;
  oauthProvider?: string;
  oauthProviders?: string[];
  oauthProviderEntries?: PluginOAuthProviderEntry[];
  oauthProviderExplicitlyEmpty?: boolean;
  credentialProvider?: string;
  credentialProviders?: string[];
  quotaProvider?: string;
  path: string;
  configured: boolean;
  registered: boolean;
  enabled: boolean;
  effectiveEnabled: boolean;
  supportsOAuth: boolean;
  logo: string;
  configFields: PluginConfigField[];
  menus: PluginMenu[];
  metadata: PluginMetadata | null;
  runtimeGeneration?: number;
  artifactSha256?: string;
  fused?: boolean;
  priority?: number;
  managementRoutes?: PluginManagementRoute[];
}

export interface PluginListResponse {
  /** Missing or malformed wire values, before display defaults are applied. */
  unavailable?: string[];
  pluginsEnabled: boolean;
  pluginsDir: string;
  plugins: PluginListEntry[];
}

export interface PluginDeleteResult {
  /** Missing or malformed wire values, before display defaults are applied. */
  unavailable?: string[];
  status: string;
  id: string;
  path: string;
  fileDeleted: boolean;
  configuredRemoved: boolean;
  restartRequired: boolean;
}

export type PluginAdaptationTier = 'native' | 'compatible';

export interface PluginCPAMPAdaptation {
  tier: PluginAdaptationTier;
  capabilities: string[];
  verifiedVersion: string;
  minCpampVersion: string;
  minCpaVersion: string;
  verifiedAt: string;
  notes?: string;
}

export type PluginInstallSourceStatus = 'matched' | 'different' | 'unknown' | 'assumed';

export interface PluginStoreEntry {
  /** Missing or malformed wire values, before display defaults are applied. */
  unavailable?: string[];
  storeId: string;
  sourceId: string;
  sourceName: string;
  sourceUrl: string;
  id: string;
  name: string;
  description: string;
  author: string;
  version: string;
  repository: string;
  installType: string;
  authRequired: boolean;
  authConfigured: boolean;
  platforms: PluginStorePlatform[];
  logo: string;
  logoToken?: string;
  homepage: string;
  license: string;
  tags: string[];
  locales?: Record<string, PluginLocaleEntry>;
  isCpamp?: boolean;
  isCpampRepository?: boolean;
  cpampAdaptation?: PluginCPAMPAdaptation;
  installed: boolean;
  installedVersion: string;
  installedSourceId?: string;
  installSourceStatus?: PluginInstallSourceStatus | string;
  path: string;
  configured: boolean;
  registered: boolean;
  enabled: boolean;
  effectiveEnabled: boolean;
  updateAvailable: boolean;
}
export interface PluginStorePlatform {
  goos: string;
  goarch: string;
}

export interface PluginStoreSource {
  unavailable?: string[];
  id: string;
  name: string;
  url: string;
  isCpamp?: boolean;
}

export interface PluginStoreSourceError {
  sourceId: string;
  sourceName: string;
  sourceUrl: string;
  message: string;
  isCpamp?: boolean;
}

export interface PluginStoreSourceStatus {
  mode: 'managed' | 'external' | 'private' | 'unavailable' | string;
  managed: boolean;
  editable: boolean;
  preference: boolean;
  configured: boolean;
  sourceUrl: string;
  sourceName: string;
  reason?: string;
}

export interface PluginStoreResponse {
  /** Missing or malformed wire values, before display defaults are applied. */
  unavailable?: string[];
  pluginsEnabled: boolean;
  pluginsDir: string;
  sources: PluginStoreSource[];
  sourceErrors: PluginStoreSourceError[];
  plugins: PluginStoreEntry[];
}

export interface PluginStoreInstallResult {
  /** Missing or malformed wire values, before display defaults are applied. */
  unavailable?: string[];
  status: string;
  sourceId: string;
  sourceName: string;
  sourceUrl: string;
  id: string;
  version: string;
  installType: string;
  path: string;
  pluginsEnabled: boolean;
  restartRequired: boolean;
}
