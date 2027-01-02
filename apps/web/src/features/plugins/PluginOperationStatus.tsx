import { useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import type { PluginOperationResult } from './pluginOperationResult';
import styles from './PluginOperationStatus.module.scss';

export function PluginOperationStatus({ result }: { result: PluginOperationResult | null }) {
  const { t } = useTranslation();
  const panel = useRef<HTMLElement>(null);
  const operation = result
    ? [
        result.id,
        result.state,
        result.reason ?? '',
        result.cleared ? '1' : '0',
        result.fields?.join(',') ?? '',
      ].join('\u0000')
    : '';
  useEffect(() => {
    const node = panel.current;
    if (!operation || !node || node.closest('[hidden]')) return;
    node.scrollIntoView({ block: 'nearest' });
  }, [operation]);
  if (!result) return null;
  const { runtime, id, state, fields, reason, targetVersion } = result;
  const list = runtime?.unavailable?.includes('plugins') ? undefined : runtime;
  const rows = list?.plugins.filter((item) => item.id === id);
  const p = rows?.length === 1 ? rows[0] : undefined;
  const unknown = t('plugin_operation.unavailable');
  const flag = (key: 'registered' | 'enabled' | 'effectiveEnabled') =>
    !p || p.unavailable?.includes(key) || typeof p[key] !== 'boolean'
      ? unknown
      : t(p[key] ? 'plugin_operation.yes' : 'plugin_operation.no');
  const running = p?.registered && !p.unavailable?.includes('registered');
  const version =
    p?.registered === false && !p.unavailable?.includes('registered')
      ? t('plugin_management.not_registered')
      : (running && !p.unavailable?.includes('version') && p.metadata?.version) || unknown;
  return (
    <section ref={panel} className={styles.status} role="status">
      <div>
        <strong>
          {t('plugin_operation.operation')} · {id}
          {targetVersion && ' → ' + targetVersion}
        </strong>
        <span>{t('plugin_operation.' + state)}</span>
        {reason && reason !== state && <span>{t('plugin_operation.' + reason)}</span>}
        {!!fields?.length && (
          <span>{t('plugin_operation.fields', { fields: fields.join(', ') })}</span>
        )}
        {result.cleared && ['partial', 'unknown', 'rejected'].includes(state) && (
          <span>{t('plugin_operation.cleared')}</span>
        )}
      </div>
      <div>
        <strong>
          {t('plugin_operation.runtime')} · {version}
        </strong>
        {p ? (
          <>
            <span>
              {t('plugin_operation.flags', {
                registered: flag('registered'),
                enabled: flag('enabled'),
                effective: flag('effectiveEnabled'),
              })}
            </span>
            {list && !list.unavailable?.includes('pluginsEnabled') && !list.pluginsEnabled && (
              <span>{t('plugin_store.global_disabled_hint')}</span>
            )}
            {running && p.runtimeGeneration !== undefined && (
              <span>{t('plugin_operation.generation', { value: p.runtimeGeneration })}</span>
            )}
            {running && p.artifactSha256 && (
              <details>
                <summary>SHA-256</summary>
                <code>{p.artifactSha256}</code>
              </details>
            )}
          </>
        ) : (
          <span>{rows?.length === 0 ? t('plugin_operation.absent') : unknown}</span>
        )}
      </div>
    </section>
  );
}
