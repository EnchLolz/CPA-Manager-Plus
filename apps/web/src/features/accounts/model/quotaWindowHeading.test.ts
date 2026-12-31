import { describe, expect, it } from 'vitest';
import type { TFunction } from 'i18next';
import type { AccountDetailQuotaWindow } from './accountDetailViewModel';
import { getQuotaWindowHeading } from './quotaWindowHeading';

const messages: Record<string, string> = {
  'antigravity_quota.five_hour_limit': '5 小时限额',
  'antigravity_quota.daily_limit': '日限额',
  'antigravity_quota.weekly_limit': '周限额',
  'antigravity_quota.monthly_limit': '月限额',
  'accounts.detail_snapshot_window_five_hour': '5 小时额度',
  'accounts.detail_snapshot_window_daily': '24 小时额度',
  'accounts.detail_snapshot_window_weekly': '周额度',
  'accounts.detail_snapshot_window_monthly': '月额度',
  'codex_quota.primary_window': '5 小时限额',
  'codex_quota.secondary_window': '周限额',
  'codex_quota.monthly_window': '月限额',
  'codex_quota.code_review_primary_window': '代码审查 5 小时限额',
  'codex_quota.code_review_secondary_window': '代码审查 周限额',
  'codex_quota.additional_primary_window': '{{name}} 5 小时限额',
  'codex_quota.additional_secondary_window': '{{name}} 周限额',
  'codex_quota.additional_monthly_window': '{{name}} 月限额',
  'accounts.detail_quota_code_review': '代码审查',
  'claude_quota.five_hour': '5 小时限额',
  'claude_quota.seven_day': '7 天限额',
  'claude_quota.seven_day_opus': '7 天 Opus',
  'claude_quota.weekly_scoped_model': '{{model}} 周限额',
  'kimi_quota.weekly_limit': '周限额',
  'xai_quota.weekly_limit': '周限额',
};
const t = ((key: string, options?: { name?: string; model?: string }) =>
  (messages[key] ?? key)
    .replace('{{name}}', options?.name ?? '')
    .replace('{{model}}', options?.model ?? '')) as TFunction;

const window = (values: Partial<AccountDetailQuotaWindow>): AccountDetailQuotaWindow =>
  ({
    key: 'five-hour',
    label: '5 小时额度',
    kind: 'five_hour',
    source: 'codex',
    limitWindowSeconds: 18_000,
    modelScope: { kind: 'all', complete: true },
    ...values,
  }) as AccountDetailQuotaWindow;

const heading = (values: Partial<AccountDetailQuotaWindow>) =>
  getQuotaWindowHeading(window(values), t);

it('keeps scoped weekly names when only snapshot identity remains', () => {
  const modelScope = { kind: 'models' as const, models: ['model-a', 'model-b'], complete: true };
  const weekly = { kind: 'weekly' as const, limitWindowSeconds: 604800, modelScope };
  for (const label of ['7-day Sonnet', 'Sonnet 周限额', '周额度', 'weekly-scoped-sonnet']) {
    expect(heading({ ...weekly, source: 'claude', key: 'weekly-scoped-sonnet', label }).title).toBe(
      'Sonnet · 周限额'
    );
  }
  for (const label of ['Spark 周限额', '周额度']) {
    expect(heading({ ...weekly, key: 'spark-weekly-0', label }).title).toBe('Spark · 周限额');
  }
  expect(
    heading({
      ...weekly,
      key: 'spark-weekly-0',
      label: 'Enterprise',
      modelScope: { ...modelScope, models: ['model-a'] },
    }).title
  ).toBe('Enterprise');
});

describe('getQuotaWindowHeading', () => {
  it('localizes live Antigravity period labels and shortens known group names', () => {
    expect(
      heading({
        source: 'antigravity',
        key: 'gemini:5h',
        label: 'Five Hour Limit Remaining',
        groupLabel: 'Gemini 模型',
      })
    ).toEqual({ title: 'Gemini · 5 小时限额', group: 'Gemini' });
    expect(
      heading({
        source: 'antigravity',
        key: 'claude:weekly',
        label: 'Weekly Limit Remaining',
        groupLabel: 'Claude 模型',
        kind: 'weekly',
        limitWindowSeconds: 604_800,
      })
    ).toEqual({ title: 'Claude · 周限额', group: 'Claude' });
    expect(heading({ source: 'antigravity', groupLabel: 'Argon', label: '5h' })).toEqual({
      title: 'Argon · 5 小时限额',
      group: 'Argon',
    });
  });

  it('handles snapshots with or without a group and with internal ids', () => {
    expect(
      heading({
        source: 'antigravity',
        key: 'gemini:weekly',
        label: '周额度',
        kind: 'weekly',
        limitWindowSeconds: 604_800,
      })
    ).toEqual({ title: 'Gemini · 周限额', group: 'Gemini' });
    expect(
      heading({
        source: 'antigravity',
        key: 'other:weekly',
        label: 'other:weekly',
        kind: 'weekly',
        limitWindowSeconds: 604_800,
      })
    ).toEqual({ title: '周限额', group: '' });
    expect(heading({ source: 'codex', key: 'primary', label: 'primary' })).toEqual({
      title: '5 小时限额',
      group: '',
    });
  });

  it('keeps native primary and scoped windows distinct', () => {
    expect(heading({})).toEqual({ title: '5 小时限额', group: '' });
    expect(
      heading({
        source: 'claude',
        key: 'seven-day-opus',
        label: '7 天 Opus',
        kind: 'weekly',
        limitWindowSeconds: 604_800,
      })
    ).toEqual({ title: 'Opus · 周限额', group: 'Opus' });
    expect(
      heading({
        source: 'claude',
        key: 'seven-day-opus',
        label: '周额度',
        kind: 'weekly',
        limitWindowSeconds: 604_800,
      })
    ).toEqual({ title: 'Opus · 周限额', group: 'Opus' });
    expect(
      heading({
        source: 'claude',
        key: 'weekly-scoped-fable',
        label: 'Fable 5 Max',
        kind: 'weekly',
        limitWindowSeconds: 604800,
      })
    ).toEqual({ title: 'Fable 5 Max · 周限额', group: 'Fable 5 Max' });
    expect(
      heading({
        key: 'code-review-weekly',
        label: '代码审查 周限额',
        kind: 'weekly',
        limitWindowSeconds: 604_800,
        modelScope: { kind: 'feature', key: 'code_review', complete: false },
      })
    ).toEqual({ title: '代码审查 · 周限额', group: '代码审查' });
    expect(
      heading({
        key: 'spark-five-hour-0',
        label: 'Spark 5 小时限额',
        modelScope: { kind: 'models', models: ['spark'], complete: true },
      })
    ).toEqual({ title: 'Spark · 5 小时限额', group: 'Spark' });
  });

  it('preserves Kimi scope, xAI products, generic groups and custom labels', () => {
    expect(
      heading({
        source: 'kimi',
        label: 'Coding · 周限额',
        kind: 'weekly',
        limitWindowSeconds: 604_800,
      })
    ).toEqual({ title: 'Coding · 周限额', group: 'Coding' });
    expect(heading({ source: 'xai', label: 'Grok', kind: 'product' })).toEqual({
      title: 'Grok',
      group: 'Grok',
    });
    expect(
      heading({
        source: 'generic',
        label: '7d',
        kind: 'weekly',
        limitWindowSeconds: 604_800,
        groupLabel: 'Premium',
      })
    ).toEqual({ title: 'Premium · 周限额', group: 'Premium' });
    expect(
      heading({
        source: 'generic',
        label: 'Requests for team',
        kind: 'weekly',
        limitWindowSeconds: 604_800,
        modelScope: { kind: 'family', key: 'Premium', complete: true },
      })
    ).toEqual({ title: 'Premium · Requests for team', group: 'Premium' });
    expect(
      heading({ source: 'generic', label: '6h', kind: 'five_hour', limitWindowSeconds: 21_600 })
    ).toEqual({ title: '6h', group: '' });
  });
});
