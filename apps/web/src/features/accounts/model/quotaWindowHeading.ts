import type { TFunction } from 'i18next';
import type { AccountDetailQuotaWindow } from './accountDetailViewModel';

type Period = 'five_hour' | 'daily' | 'weekly' | 'monthly';

const periods: Record<Period, { seconds: number; key: string }> = {
  five_hour: { seconds: 18_000, key: 'five_hour_limit' },
  daily: { seconds: 86_400, key: 'daily_limit' },
  weekly: { seconds: 604_800, key: 'weekly_limit' },
  monthly: { seconds: 2_592_000, key: 'monthly_limit' },
};

const periodAliases: Record<Period, RegExp> = {
  five_hour: /^(?:five[ -]hour|5[ -]?hour|5h)(?:\s+(?:limit|quota)(?:\s+remaining)?)?$/i,
  daily: /^(?:daily|24[ -]?hour|24h)(?:\s+(?:limit|quota)(?:\s+remaining)?)?$/i,
  weekly: /^(?:weekly|week|seven[ -]day|7[ -]?day|7d)(?:\s+(?:limit|quota)(?:\s+remaining)?)?$/i,
  monthly: /^(?:monthly|month|30[ -]?day|30d)(?:\s+(?:limit|quota)(?:\s+remaining)?)?$/i,
};

const claudeScopes = new Map([
  ['seven-day-opus', 'Opus'],
  ['seven-day-sonnet', 'Sonnet'],
  ['seven-day-oauth-apps', 'OAuth'],
  ['seven-day-cowork', 'Cowork'],
]);

const antigravityGroup = (value: string, t: TFunction): string => {
  if (
    value === t('antigravity_quota.group_gemini_models') ||
    /^gemini(?:[ _-]models| 模型)?$/i.test(value)
  )
    return 'Gemini';
  if (
    value === t('antigravity_quota.group_claude_gpt_models') ||
    /^(?:claude(?:[ _-](?:and[ _-])?gpt)?(?:[ _-]models| 模型)?|external)$/i.test(value)
  )
    return 'Claude';
  return value;
};

const marker = '__quota_scope__';
const extractScope = (label: string, template: string): string => {
  const [before, after] = template.split(marker);
  return after !== undefined && label.startsWith(before) && label.endsWith(after)
    ? label.slice(before.length, label.length - after.length).trim()
    : '';
};

const readableScope = (id: string): string =>
  id.replace(/[-_]+/g, ' ').replace(/^./, (first) => first.toUpperCase());

/** A presentation-only heading; the returned group can also be used as a sort key. */
export const getQuotaWindowHeading = (
  q: AccountDetailQuotaWindow,
  t: TFunction
): { title: string; group: string } => {
  const id = (q.providerWindowId || q.key).trim();
  let label = q.label.trim();
  let group = q.groupLabel?.trim() || '';
  const scope = q.modelScope;
  if (!group && scope && scope.kind === 'family' && scope.key && q.source !== 'codex') {
    group = scope.key.trim();
  }
  if (!group && q.source === 'generic' && scope?.kind === 'models' && scope.models?.length === 1) {
    group = scope.models[0].trim();
  }
  if (q.source === 'antigravity') {
    if (!group) {
      const prefix = id.includes(':') ? id.split(':')[0] : '';
      if (/argon/i.test(prefix)) group = 'Argon';
      else if (/gpt|claude|external/i.test(prefix)) group = 'Claude';
      else if (/gemini/i.test(prefix)) group = 'Gemini';
    }
    group = antigravityGroup(group, t);
  }

  // Some live labels already include the group (notably Kimi).
  const parts = label.split(' · ');
  if (parts.length === 2) {
    if (!group) group = parts[0].trim();
    if (parts[0].trim().toLowerCase() === group.toLowerCase()) label = parts[1].trim();
  }
  if (!group && q.kind === 'product') group = label;

  const kind = q.kind;
  if (kind === 'five_hour' || kind === 'weekly' || kind === 'daily' || kind === 'monthly') {
    const { seconds, key } = periods[kind];
    const duration = q.limitWindowSeconds;
    const standard =
      !duration ||
      duration === seconds ||
      (kind === 'monthly' && duration >= 28 * 86_400 && duration <= 31 * 86_400);
    const period = t(`antigravity_quota.${key}`);
    const snapshot = t(`accounts.detail_snapshot_window_${kind}`);
    const nativeId =
      label === id && (q.source === 'antigravity' || q.source === 'claude' || q.source === 'codex');
    const known =
      nativeId ||
      label === snapshot ||
      label === period ||
      periodAliases[kind].test(label.replace(/\s+/g, ' '));
    if (standard && q.source === 'claude' && kind === 'weekly') {
      const scopeName = claudeScopes.get(id);
      if (id.startsWith('weekly-scoped-')) {
        const model = extractScope(label, t('claude_quota.weekly_scoped_model', { model: marker }));
        group =
          model ||
          (!known
            ? label.replace(/^(?:7-day|weekly)\s+/i, '')
            : group || readableScope(id.slice('weekly-scoped-'.length)));
        label = period;
      } else if (scopeName || known || label === t('claude_quota.seven_day')) {
        group = scopeName ?? group;
        label = period;
      }
    } else if (standard && q.source === 'codex' && kind !== 'daily') {
      const suffix = kind === 'five_hour' ? 'primary' : kind === 'weekly' ? 'secondary' : 'monthly';
      const localized = t(`codex_quota.${suffix}_window`);
      if (id.startsWith('code-review-')) {
        group = t('accounts.detail_quota_code_review');
        label = localized;
      } else if (known || label === localized) {
        const prefix = id.match(/^(.+)-(?:five-hour|weekly|monthly)-\d+$/)?.[1];
        if (!group && prefix) group = readableScope(prefix);
        if (!group && scope?.kind === 'family' && scope.key && scope.key !== 'codex_main')
          group = readableScope(scope.key);
        if (!group && scope?.kind === 'models') group = scope.models?.join(', ') || '';
        label = localized;
      } else {
        // Additional windows already carry a localized name; retain their product identity.
        const name = extractScope(
          label,
          t(`codex_quota.additional_${suffix}_window`, { name: marker })
        );
        if (name) {
          group = name;
          label = localized;
        }
      }
    } else if (
      standard &&
      (known ||
        (q.source === 'claude' && kind === 'five_hour' && label === t('claude_quota.five_hour')) ||
        (q.source === 'kimi' && kind === 'weekly' && label === t('kimi_quota.weekly_limit')))
    ) {
      label = period;
    } else if (
      standard &&
      q.source === 'antigravity' &&
      group &&
      label.startsWith(group + ' ') &&
      periodAliases[kind].test(label.slice(group.length + 1))
    ) {
      label = period;
    }
  }
  if (group && label.toLowerCase() === group.toLowerCase()) label = '';
  return { title: [group, label].filter(Boolean).join(' · '), group };
};
