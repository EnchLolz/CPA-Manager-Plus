import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import i18n from './index';
import { referenceText as r } from './configurationReference';
import { configurationText as c } from './configurationWorkspace';

// The gateway page is one write per page group. These assertions pin the copy
// that used to describe the removed per-field writes, in every locale the page
// ships, so a translator cannot quietly restore a false statement.
const LOCALES = ['en-US', 'zh-CN', 'zh-TW', 'ru'] as const;

describe('configuration workspace copy', () => {
  let previous: string | undefined;

  beforeAll(() => {
    previous = i18n.resolvedLanguage;
  });

  afterAll(async () => {
    if (previous) await i18n.changeLanguage(previous);
  });

  async function each(locale: (typeof LOCALES)[number]) {
    await i18n.changeLanguage(locale);
    return {
      text: (key: Parameters<typeof c>[0]) => c(key),
    };
  }

  it('describes group saves instead of claiming only retry controls are live', async () => {
    for (const locale of LOCALES) {
      const { text } = await each(locale);
      // "only retry controls read live values" was true for the removed C2 page.
      expect(text('gatewayHelp').toLowerCase()).not.toContain('only retry');
      expect(text('catalogNotice').toLowerCase()).not.toContain('only retry');
      expect(text('catalogNotice')).not.toContain('仅重试');
      expect(text('catalogNotice')).not.toContain('僅重試');
      expect(text('catalogNotice')).not.toContain('только для повторов');
      // Each locale names the group-level write that actually happens.
      expect(text('gatewayHelp').length).toBeGreaterThan(20);
    }
  });

  it('never describes a save as one operation per field', async () => {
    for (const locale of LOCALES) {
      const { text } = await each(locale);
      // "each changed field is saved as a separate operation".
      expect(text('diffHelp')).not.toContain('separate operation');
      expect(text('diffHelp')).not.toContain('独立 operation');
      expect(text('diffHelp')).not.toContain('獨立 operation');
      expect(text('diffHelp')).not.toContain('отдельной операцией');
      // The notice used to talk about "the two retry controls".
      expect(text('diffNotice').toLowerCase()).not.toContain('two retry');
      expect(text('diffNotice')).not.toContain('两个 Retry');
      expect(text('diffNotice')).not.toContain('兩個 Retry');
      expect(text('diffNotice')).not.toContain('Два действия повторов');
    }
  });

  it('does not tell the user that discarding drafts signs them out', async () => {
    for (const locale of LOCALES) {
      const { text } = await each(locale);
      // The per-group discard dialog must describe a discard, not a sign-out.
      for (const key of ['discardTitle', 'discardHelp', 'confirmDiscard'] as const) {
        expect(text(key)).not.toMatch(/sign out|退出登录|登出|退出登入|выйти/i);
      }
      expect(text('discardTitle').length).toBeGreaterThan(5);
    }
    // The session-end dialog keeps its own sign-out wording; the two are distinct.
    const leaving = await each('zh-CN');
    expect(leaving.text('leaveTitle')).toContain('退出登录');
    const discarding = await each('en-US');
    expect(discarding.text('discardTitle')).not.toBe(discarding.text('leaveTitle'));
  });

  it('states each new rejection and control in every locale', async () => {
    const english: Record<string, string> = {};
    for (const locale of LOCALES) {
      const { text } = await each(locale);
      for (const key of [
        'valueInheritOn',
        'valueInheritOff',
        'profileSingleEdit',
        'fieldPrivateRange',
        'groupSavePrivateRange',
        'groupSavePrivateRangeDetail',
        'groupSaveGenerationMismatch',
        'groupSaveLegacyBlocked',
        'groupSaveNoDefault',
        'operationPartial',
        'runtimeLinkHelp',
        'reasonLegacyBlocked',
        'sourcePluginsManagedOnly',
      ] as const) {
        expect(text(key).trim().length).toBeGreaterThan(0);
        if (locale === 'en-US') english[key] = text(key);
        // A locale that was left as the English fallback would repeat it here.
        else expect(text(key)).not.toBe(english[key] ?? text(key));
      }
      // The control states which CPA default "inherit" resolves to, so the two
      // inherit labels are never the same string.
      expect(text('valueInheritOn')).not.toBe(text('valueInheritOff'));
    }
  });

  it('describes expanded YAML source scope and protected boundaries in every locale', async () => {
    for (const locale of LOCALES) {
      const { text } = await each(locale);
      const scope = text('sourceNoticeScope');
      for (const token of [
        'server.kv-store',
        'observability',
        'models',
        'credentials',
        'plugins',
        'config-version',
        'management',
        'access',
        'api-keys',
        'server.host/port/tls',
        'server.kv-store.path',
        'oauth.auth-dir',
        'plugins.enabled',
        'plugins.dir',
        'plugins.store-auth',
      ]) {
        expect(scope).toContain(token);
      }
    }
  });

  it('keeps retry, credential cap, cooldown wait, and stream bootstrap semantics consistent across all locales', async () => {
    const englishReference: Record<string, string> = {};
    const englishWorkspace: Record<string, string> = {};

    for (const locale of LOCALES) {
      const { text } = await each(locale);

      for (const key of [
        'count',
        'countHelp',
        'credentials',
        'credentialsHelp',
        'interval',
        'intervalHelp',
        'bootstrap',
        'bootstrapHelp',
      ] as const) {
        const value = r(key);
        expect(value.trim().length).toBeGreaterThan(0);
        if (locale === 'en-US') englishReference[key] = value;
        else expect(value).not.toBe(englishReference[key]);
      }

      for (const key of [
        'retryHelp',
        'streamingTitle',
        'streamingHelp',
        'retryCountMeaning',
        'retryIntervalMeaning',
      ] as const) {
        const value = text(key);
        expect(value.trim().length).toBeGreaterThan(0);
        if (locale === 'en-US') englishWorkspace[key] = value;
        else expect(value).not.toBe(englishWorkspace[key]);
      }

      // Guard against the old incorrect wording that conflated request-retry
      // with distinct credential count or claimed 0 disables all retries.
      expect(r('countHelp')).not.toMatch(
        /How many different credentials CPA may try for one request|单个请求最多尝试多少个不同凭据|單個請求最多嘗試多少個不同憑證|Сколько разных учётных данных CPA пробует на запрос/i
      );
      expect(r('countHelp')).toContain('0');
      expect(r('credentialsHelp')).toContain('0');
      expect(r('intervalHelp')).toContain('0');
      expect(r('bootstrapHelp')).toContain('0');
      expect(r('bootstrapHelp')).toContain('Home');
      expect(r('bootstrapHelp')).toMatch(/keepalive|保活心跳/i);
      expect(r('bootstrapHelp')).not.toMatch(
        /before the first byte|首字节发出前|首位元組發出前|до отправки первого байта/i
      );
      expect(text('streamingHelp')).toMatch(/keepalive|保活/i);

      const accountRetryHint = i18n.t('accounts.config_request_retry_hint');
      expect(accountRetryHint).toContain('0');
      expect(accountRetryHint).not.toMatch(
        /0 disables retries|0\s*表示不重试|0\s*表示不重試|0 отключает повторы/i
      );

      const dashboardRetryLabel = i18n.t('basic_settings.retry_count_label');
      expect(dashboardRetryLabel).not.toMatch(/^Retry Count:?$|^重试次数:?$|^重試次數:?$|^Количество повторов:?$/);

      const visualRequestRetryHint = i18n.t(
        'config_management.visual.sections.network.request_retry_hint'
      );
      expect(visualRequestRetryHint).toContain('0');
      const visualIntervalHint = i18n.t(
        'config_management.visual.sections.network.max_retry_interval_hint'
      );
      expect(visualIntervalHint).toContain('0');

      const visualBootstrapHint = i18n.t('config_management.visual.sections.streaming.bootstrap_hint');
      expect(visualBootstrapHint).toContain('0');
      expect(visualBootstrapHint).toContain('Home');
      expect(visualBootstrapHint).toMatch(/keepalive|保活心跳/i);
      expect(visualBootstrapHint).not.toMatch(
        /before the first byte|首字节发出前|首位元組發出前|до отправки первого байта/i
      );

      const visualMaxCredsHint = i18n.t(
        'config_management.visual.sections.network.max_retry_credentials_hint'
      );
      expect(visualMaxCredsHint).toContain('0');
      expect(visualMaxCredsHint).not.toMatch(/legacy/i);
    }
  });
});
