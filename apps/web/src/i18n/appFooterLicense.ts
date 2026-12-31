import { useSyncExternalStore } from 'react';

export type FooterLicenseLanguage = 'en' | 'zh-CN' | 'zh-TW' | 'ru';

const messages = {
  en: {
    trigger: 'Licenses',
    title: 'Licenses & third-party notices',
    close: 'Close',
    intro: 'Licenses and third-party notices are bundled with this build and require no external network access.',
    cpampHeading: 'CPAMP License (MIT)',
    bundledSourcesHeading: 'Bundled assets & upstream notices ({{count}})',
    trademarkHeading: 'Third-party trademark notice',
    thirdPartyHeading: 'Third-party notices ({{count}} packages)',
    licenseExpression: 'License',
    loadFailed: 'Could not load license notices.',
    loadFailedReload: 'Could not load license notices. Reload the page if this persists.',
    retry: 'Retry',
    reload: 'Reload page',
  },
  'zh-CN': {
    trigger: '开源许可',
    title: '开源许可与第三方声明',
    close: '关闭',
    intro: '许可证及第三方声明随当前版本内置，无需访问外部服务。',
    cpampHeading: 'CPAMP 许可证（MIT）',
    bundledSourcesHeading: '内置静态资源与上游声明（{{count}} 项）',
    trademarkHeading: '第三方商标声明',
    thirdPartyHeading: '第三方声明（{{count}} 个软件包）',
    licenseExpression: '许可证',
    loadFailed: '无法加载开源许可声明。',
    loadFailedReload: '无法加载开源许可声明；若重试仍失败，请刷新页面。',
    retry: '重试',
    reload: '刷新页面',
  },
  'zh-TW': {
    trigger: '開源授權',
    title: '開源授權與第三方聲明',
    close: '關閉',
    intro: '授權條款及第三方聲明隨目前版本內建，無需存取外部服務。',
    cpampHeading: 'CPAMP 授權（MIT）',
    bundledSourcesHeading: '內建靜態資源與上游聲明（{{count}} 項）',
    trademarkHeading: '第三方商標聲明',
    thirdPartyHeading: '第三方聲明（{{count}} 個套件）',
    licenseExpression: '授權',
    loadFailed: '無法載入開源授權聲明。',
    loadFailedReload: '無法載入開源授權聲明；若重試仍失敗，請重新整理頁面。',
    retry: '重試',
    reload: '重新整理頁面',
  },
  ru: {
    trigger: 'Лицензии',
    title: 'Лицензии и уведомления третьих сторон',
    close: 'Закрыть',
    intro: 'Лицензии и уведомления третьих сторон встроены в эту сборку и не требуют доступа к внешним сервисам.',
    cpampHeading: 'Лицензия CPAMP (MIT)',
    bundledSourcesHeading: 'Встроенные ресурсы и уведомления upstream ({{count}})',
    trademarkHeading: 'Уведомление о товарных знаках третьих сторон',
    thirdPartyHeading: 'Уведомления третьих сторон ({{count}} пакетов)',
    licenseExpression: 'Лицензия',
    loadFailed: 'Не удалось загрузить уведомления о лицензиях.',
    loadFailedReload: 'Не удалось загрузить уведомления о лицензиях. Если проблема сохраняется, обновите страницу.',
    retry: 'Повторить',
    reload: 'Обновить страницу',
  },
} as const;

export type FooterLicenseKey = keyof (typeof messages)['en'];

const resolveLanguage = (raw: string | undefined): FooterLicenseLanguage => {
  const normalized = (raw || '').trim().toLowerCase();
  // Non-Chinese locales must never fall back to a Chinese translation: map
  // Russian to its bundled copy and every other non-Chinese tag (including
  // unsupported ones such as `ja` or `de`) to English.
  if (normalized === 'ru' || normalized.startsWith('ru-')) return 'ru';
  if (
    normalized === 'zh-tw' ||
    normalized === 'zh-hk' ||
    normalized === 'zh-mo' ||
    normalized.startsWith('zh-hant')
  ) {
    return 'zh-TW';
  }
  if (normalized === 'zh' || normalized.startsWith('zh-')) return 'zh-CN';
  return 'en';
};

export const appFooterLicenseLanguage = (): FooterLicenseLanguage => {
  if (typeof document === 'undefined') return 'en';
  return resolveLanguage(document.documentElement?.lang);
};

// Both the Console/Panel i18n instance (`src/i18n/index.ts`) and the Full Web
// Bootstrap i18n instance (`src/i18n/fullweb.ts`) keep `<html lang>` synced on
// every language change. Observing that attribute lets AppFooter stay reactive
// across every entry point without pulling either i18n bundle into the other.
const subscribeDocumentLanguage = (listener: () => void): (() => void) => {
  if (
    typeof document === 'undefined' ||
    !document.documentElement ||
    typeof MutationObserver === 'undefined'
  ) {
    return () => {};
  }
  const observer = new MutationObserver(listener);
  observer.observe(document.documentElement, {
    attributes: true,
    attributeFilter: ['lang'],
  });
  return () => observer.disconnect();
};

export const useAppFooterLicenseLanguage = (): FooterLicenseLanguage =>
  useSyncExternalStore(
    subscribeDocumentLanguage,
    appFooterLicenseLanguage,
    () => 'en' as FooterLicenseLanguage
  );

export const appFooterLicenseText = (
  key: FooterLicenseKey,
  values?: Record<string, string | number>,
  language: FooterLicenseLanguage = appFooterLicenseLanguage()
): string => {
  const template = messages[language][key];
  if (!values) return template;
  return template.replace(/\{\{(\w+)\}\}/g, (match, name: string) =>
    Object.prototype.hasOwnProperty.call(values, name) ? String(values[name]) : match
  );
};
