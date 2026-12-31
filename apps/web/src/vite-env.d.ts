/// <reference types="vite/client" />

declare const __PANEL_LITE__: boolean;

declare module 'virtual:license-notices' {
  export type LicenseNoticeKind = 'license' | 'trademark';
  export type LicenseNoticeSourceKind = 'npm' | 'bundled-source';

  export interface LicenseNoticeFileRef {
    path: string;
    textIndex: number;
    kind?: LicenseNoticeKind;
    /** Stable unique key: `<dependency name>@<version>/<path>` (trademark notices). */
    sourceKey?: string;
  }

  export interface LicenseNoticePackage {
    name: string;
    version: string;
    licenseExpression: string;
    sourceKind?: LicenseNoticeSourceKind;
    repository?: string;
    files: LicenseNoticeFileRef[];
  }

  export interface LicenseNoticesBundle {
    schemaVersion: 1;
    license: string;
    texts: string[];
    trademarkNotices: LicenseNoticeFileRef[];
    bundledSources: LicenseNoticePackage[];
    packages: LicenseNoticePackage[];
  }

  const bundle: LicenseNoticesBundle;
  export default bundle;
}
