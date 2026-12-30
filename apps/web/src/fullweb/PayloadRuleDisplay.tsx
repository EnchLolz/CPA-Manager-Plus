import { useMemo, useState } from 'react';
import { configurationText as c } from '../i18n/configurationWorkspace';
import type { GatewayFamilyMeta } from './gatewayCatalog';
import {
  describePayloadRule,
  describePayloadRuleDetail,
  type PayloadRuleListDiff,
  type RuleConditionDisplay,
  type RuleOperationPreviewItem,
} from './gatewayPayloadRules';

function conditionKindLabel(kind: RuleConditionDisplay['kind']): string {
  switch (kind) {
    case 'headers':
      return c('conditionHeaders');
    case 'match':
      return c('conditionMatch');
    case 'not-match':
      return c('conditionNotMatch');
    case 'exist':
      return c('conditionExist');
    case 'not-exist':
      return c('conditionNotExist');
  }
}

function renderProtocolText(fromProtocol?: string, protocol?: string): string {
  if (fromProtocol && protocol) return `${fromProtocol} → ${protocol}`;
  if (fromProtocol) return `${fromProtocol} → *`;
  if (protocol) return protocol;
  return '';
}

function renderOperationChip(item: RuleOperationPreviewItem, index: number) {
  if (item.kind === 'filter') {
    return (
      <span className="rule-op-item" key={index}>
        <code className="rule-op-path">{item.path}</code>
      </span>
    );
  }
  if (item.kind === 'replace') {
    return (
      <span className="rule-op-item" key={index}>
        <code className="rule-op-value">{item.replaceSearch}</code>
        <span className="rule-op-arrow" aria-hidden="true">→</span>
        <code className="rule-op-value">{item.replaceWith}</code>
      </span>
    );
  }
  return (
    <span className="rule-op-item" key={index}>
      <code className="rule-op-path">{item.path}</code>
      <span className="rule-op-arrow" aria-hidden="true">→</span>
      <code className={item.kind === 'raw' ? 'rule-op-value rule-raw-code' : 'rule-op-value'}>
        {item.value}
      </code>
    </span>
  );
}

/**
 * Shared rule summary + on-demand expandable detail view used by both
 * FreshGatewayWorkspace family cards and GatewayRuleEditor rule list rows.
 */
export function PayloadRuleRow({
  rule,
  family,
  index,
  expanded,
  onToggleExpand,
  testIdPrefix,
  highlighted = false,
  foldedMatchNote = false,
  matchedFields,
  actions,
}: {
  rule: unknown;
  family: GatewayFamilyMeta;
  index: number;
  expanded: boolean;
  onToggleExpand: () => void;
  testIdPrefix: string;
  highlighted?: boolean;
  foldedMatchNote?: boolean;
  matchedFields?: string[];
  actions?: React.ReactNode;
}) {
  const [showFullDetail, setShowFullDetail] = useState(false);
  const presentation = useMemo(() => describePayloadRule(rule, family), [family, rule]);
  const detail = useMemo(
    () => (expanded ? describePayloadRuleDetail(rule, family, { full: showFullDetail }) : null),
    [expanded, family, rule, showFullDetail]
  );
  const matchedLookup = useMemo(() => {
    const map: Record<string, true> = {};
    for (const field of matchedFields ?? []) {
      map[field] = true;
    }
    return map;
  }, [matchedFields]);

  return (
    <div
      className={
        'rule-item-card' +
        (expanded ? ' is-expanded' : '') +
        (highlighted ? ' is-search-match' : '')
      }
      data-testid={`${testIdPrefix}-rule-${index}`}
    >
      <div className="rule-item-head">
        <div className="rule-item-body">
          <div className="rule-item-models">
            <span className="badge rule-index-badge">#{index + 1}</span>
            {presentation.models.length ? (
              presentation.models.map((model, modelIdx) => {
                const proto = renderProtocolText(model.fromProtocol, model.protocol);
                return (
                  <span className="rule-model-group" key={modelIdx}>
                    <code className="rule-model-name">{model.name}</code>
                    {proto ? <span className="rule-proto-tag">{proto}</span> : null}
                    {model.previewConditions.map((cond, condIdx) => (
                      <span className="rule-cond-chip" key={condIdx}>
                        {conditionKindLabel(cond.kind)}:{' '}
                        <code>{cond.path}</code>
                        {cond.value !== undefined ? `=${cond.value}` : ''}
                      </span>
                    ))}
                    {model.hiddenConditionCount > 0 ? (
                      <span className="rule-more-tag">+{model.hiddenConditionCount}</span>
                    ) : null}
                  </span>
                );
              })
            ) : (
              <code className="rule-model-name">?</code>
            )}
          </div>
          <div className="rule-item-ops">
            <span className={'rule-action-tag' + (presentation.isRaw ? ' is-raw' : '')}>
              {presentation.actionLabel}
            </span>
            {presentation.replaceScope ? (
              <span className="rule-scope-tag">
                {presentation.replaceScope} ({presentation.totalOperationCount})
              </span>
            ) : null}
            {presentation.previewItems.length > 0 ? (
              <div className="rule-op-list">
                {presentation.previewItems.map((item, itemIdx) =>
                  renderOperationChip(item, itemIdx)
                )}
                {presentation.hiddenOperationCount > 0 ? (
                  <span className="rule-more-tag">+{presentation.hiddenOperationCount}</span>
                ) : null}
              </div>
            ) : (
              <span className="detail">
                {family.replace
                  ? c('ruleCount', 0)
                  : c(family.filter ? 'rulePathCount' : 'ruleParamCount', 0)}
              </span>
            )}
          </div>
          {foldedMatchNote ? (
            <p className="rule-search-folded-note" data-testid={`${testIdPrefix}-rule-${index}-folded-hit`}>
              {c('ruleSearchFoldedHit')}
            </p>
          ) : null}
        </div>
        <div className="rule-item-controls">
          <button
            type="button"
            className="btn btn-secondary btn-xs"
            aria-expanded={expanded}
            data-testid={`${testIdPrefix}-rule-${index}-toggle`}
            onClick={onToggleExpand}
          >
            {expanded ? c('ruleDetailsCollapse') : c('ruleDetailsExpand')}
          </button>
          {actions}
        </div>
      </div>
      {expanded && detail ? (
        <div className="rule-detail-panel" data-testid={`${testIdPrefix}-rule-${index}-detail`}>
          <div className="rule-detail-section">
            <span className="rule-detail-heading">{c('ruleModels')}</span>
            <ul className="rule-detail-list">
              {detail.models.map((model, modelIdx) => {
                const proto = renderProtocolText(model.fromProtocol, model.protocol);
                const modelMatched = Boolean(
                  matchedLookup[model.name] ||
                    (model.protocol && matchedLookup[model.protocol]) ||
                    (model.fromProtocol && matchedLookup[model.fromProtocol])
                );
                return (
                  <li
                    className={'rule-detail-entry' + (modelMatched ? ' is-search-hit' : '')}
                    data-search-hit={modelMatched ? 'true' : undefined}
                    key={modelIdx}
                  >
                    <div className="rule-detail-model-line">
                      <code className="rule-model-name">{model.name}</code>
                      {proto ? <span className="rule-proto-tag">{proto}</span> : null}
                    </div>
                    {model.conditions.length > 0 ? (
                      <ul className="rule-detail-sublist">
                        {model.conditions.map((cond, condIdx) => (
                          <li key={condIdx}>
                            <span className="rule-detail-cond-kind">
                              {conditionKindLabel(cond.kind)}
                            </span>{' '}
                            <code className="rule-op-path">{cond.path}</code>
                            {cond.value !== undefined ? (
                              <>
                                {' '}
                                <span className="rule-op-arrow" aria-hidden="true">=</span>{' '}
                                <code className="rule-detail-code">{cond.value}</code>
                              </>
                            ) : null}
                          </li>
                        ))}
                      </ul>
                    ) : null}
                  </li>
                );
              })}
            </ul>
          </div>
          <div className="rule-detail-section">
            <span className="rule-detail-heading">
              {detail.actionLabel}
              {detail.replaceScope ? ` · ${detail.replaceScope}` : ''}
            </span>
            {detail.items.length > 0 ? (
              <ul className="rule-detail-list">
                {detail.items.map((item, itemIdx) => {
                  const pathMatched = Boolean(item.path && matchedLookup[item.path]);
                  return (
                    <li
                      className={'rule-detail-entry' + (pathMatched ? ' is-search-hit' : '')}
                      data-search-hit={pathMatched ? 'true' : undefined}
                      key={itemIdx}
                    >
                      {item.kind === 'filter' ? (
                        <code className="rule-op-path">{item.path}</code>
                      ) : item.kind === 'replace' ? (
                        <div className="rule-detail-replace-pair">
                          <code className="rule-detail-code rule-raw-code">{item.replaceSearch}</code>
                          <span className="rule-op-arrow" aria-hidden="true">→</span>
                          <code className="rule-detail-code rule-raw-code">{item.replaceWith}</code>
                        </div>
                      ) : (
                        <div className="rule-detail-param-entry">
                          <code className="rule-op-path">{item.path}</code>
                          <span className="rule-op-arrow" aria-hidden="true">→</span>
                          {item.multiline ? (
                            <pre className="rule-detail-pre">{item.value}</pre>
                          ) : (
                            <code
                              className={
                                item.kind === 'raw'
                                  ? 'rule-detail-code rule-raw-code'
                                  : 'rule-detail-code'
                              }
                            >
                              {item.value}
                            </code>
                          )}
                        </div>
                      )}
                    </li>
                  );
                })}
              </ul>
            ) : (
              <p className="detail">{c('ruleEmpty')}</p>
            )}
          </div>
          {detail.truncated || showFullDetail ? (
            <div className="rule-detail-truncation">
              {detail.truncated ? <p className="detail">{c('ruleDetailTruncated')}</p> : null}
              <button
                type="button"
                className="btn btn-secondary btn-xs"
                data-testid={`${testIdPrefix}-rule-${index}-full-toggle`}
                onClick={() => setShowFullDetail((current) => !current)}
              >
                {showFullDetail ? c('ruleDetailShowLess') : c('ruleDetailShowFull')}
              </button>
            </div>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

function RuleDiffCompactLine({
  rule,
  family,
  index,
}: {
  rule: unknown;
  family: GatewayFamilyMeta;
  index: number;
}) {
  const detail = useMemo(() => describePayloadRuleDetail(rule, family), [family, rule]);
  return (
    <div className="rule-diff-snapshot">
      <div className="rule-diff-snapshot-head">
        <span className="badge rule-index-badge">#{index}</span>
        {detail.models.map((m, idx) => {
          const proto = renderProtocolText(m.fromProtocol, m.protocol);
          return (
            <span className="rule-model-group" key={idx}>
              <code className="rule-model-name">{m.name}</code>
              {proto ? <span className="rule-proto-tag">{proto}</span> : null}
              {m.conditions.map((cond, cIdx) => (
                <span className="rule-cond-chip" key={cIdx}>
                  {conditionKindLabel(cond.kind)}: <code>{cond.path}</code>
                  {cond.value !== undefined ? `=${cond.value}` : ''}
                </span>
              ))}
            </span>
          );
        })}
      </div>
      <div className="rule-diff-snapshot-ops">
        <span className={'rule-action-tag' + (detail.isRaw ? ' is-raw' : '')}>
          {detail.actionLabel}
        </span>
        {detail.replaceScope ? (
          <span className="rule-scope-tag">{detail.replaceScope}</span>
        ) : null}
        {detail.items.map((item, idx) =>
          item.kind === 'filter' ? (
            <code className="rule-op-path" key={idx}>{item.path}</code>
          ) : item.kind === 'replace' ? (
            <span className="rule-op-item" key={idx}>
              <code className="rule-op-value rule-raw-code">{item.replaceSearch}</code>
              <span className="rule-op-arrow" aria-hidden="true">→</span>
              <code className="rule-op-value rule-raw-code">{item.replaceWith}</code>
            </span>
          ) : (
            <span className="rule-op-item" key={idx}>
              <code className="rule-op-path">{item.path}</code>
              <span className="rule-op-arrow" aria-hidden="true">→</span>
              <code
                className={
                  item.kind === 'raw' || item.multiline
                    ? 'rule-op-value rule-raw-code'
                    : 'rule-op-value'
                }
              >
                {item.value}
              </code>
            </span>
          )
        )}
      </div>
    </div>
  );
}

/**
 * Shared diff renderer for payload rule lists (used in View Changes modal and 3-way conflict view).
 */
export function PayloadRuleDiffView({
  family,
  diff,
  beforeLabel,
  afterLabel,
  testId,
}: {
  family: GatewayFamilyMeta;
  diff: PayloadRuleListDiff;
  beforeLabel?: string;
  afterLabel?: string;
  testId?: string;
}) {
  const fromLabel = beforeLabel ?? c('ruleDiffBefore');
  const toLabel = afterLabel ?? c('ruleDiffAfter');

  if (!diff.changed) {
    return null;
  }

  if (diff.mode === 'side-by-side') {
    return (
      <div className="rule-diff-block" data-testid={testId}>
        <p className="detail">{c('ruleDiffSideBySideHint')}</p>
        {diff.protectedContentChanged ? (
          <p className="notice warn" data-testid={testId ? `${testId}-protected` : undefined}>
            {c('ruleProtectedChanged')}
          </p>
        ) : null}
        <div className="rule-diff-columns">
          <div className="rule-diff-column">
            <strong className="rule-diff-col-title">
              {fromLabel} ({c('ruleCount', diff.beforeCount)})
            </strong>
            {diff.beforeRules.length ? (
              diff.beforeRules.map((rule, idx) => (
                <RuleDiffCompactLine key={idx} rule={rule} family={family} index={idx + 1} />
              ))
            ) : (
              <p className="detail">{c('ruleEmpty')}</p>
            )}
          </div>
          <div className="rule-diff-column">
            <strong className="rule-diff-col-title">
              {toLabel} ({c('ruleCount', diff.afterCount)})
            </strong>
            {diff.afterRules.length ? (
              diff.afterRules.map((rule, idx) => (
                <RuleDiffCompactLine key={idx} rule={rule} family={family} index={idx + 1} />
              ))
            ) : (
              <p className="detail">{c('ruleEmpty')}</p>
            )}
          </div>
        </div>
      </div>
    );
  }

  return (
    <div className="rule-diff-block" data-testid={testId}>
      {diff.cleared ? <p className="detail">{c('ruleDiffCleared')}</p> : null}
      <ul className="rule-diff-entries">
        {diff.entries.map((entry, idx) => {
          const badgeKey =
            entry.kind === 'added'
              ? 'ruleDiffAdded'
              : entry.kind === 'removed'
                ? 'ruleDiffRemoved'
                : entry.kind === 'moved'
                  ? 'ruleDiffMoved'
                  : 'ruleDiffModified';
          const positionText =
            entry.kind === 'moved' || entry.kind === 'modified'
              ? entry.beforeIndex === entry.afterIndex
                ? `#${entry.afterIndex}`
                : `#${entry.beforeIndex} → #${entry.afterIndex}`
              : `#${entry.afterIndex ?? entry.beforeIndex}`;
          return (
            <li className={`rule-diff-entry is-${entry.kind}`} key={idx}>
              <div className="rule-diff-entry-head">
                <span className={`rule-diff-badge is-${entry.kind}`}>{c(badgeKey)}</span>
                <span className="badge rule-index-badge">{positionText}</span>
                {entry.protectedContentChanged ? (
                  <span className="rule-diff-protected-tag">{c('ruleProtectedChanged')}</span>
                ) : null}
              </div>
              {entry.kind === 'added' && entry.afterRule !== undefined ? (
                <RuleDiffCompactLine
                  rule={entry.afterRule}
                  family={family}
                  index={entry.afterIndex ?? 1}
                />
              ) : null}
              {entry.kind === 'removed' && entry.beforeRule !== undefined ? (
                <RuleDiffCompactLine
                  rule={entry.beforeRule}
                  family={family}
                  index={entry.beforeIndex ?? 1}
                />
              ) : null}
              {entry.kind === 'moved' && entry.afterRule !== undefined ? (
                <RuleDiffCompactLine
                  rule={entry.afterRule}
                  family={family}
                  index={entry.afterIndex ?? 1}
                />
              ) : null}
              {entry.kind === 'modified' ? (
                <div className="rule-diff-modified-pair">
                  <div className="rule-diff-side is-before">
                    <span className="rule-diff-side-label">{fromLabel}</span>
                    <RuleDiffCompactLine
                      rule={entry.beforeRule}
                      family={family}
                      index={entry.beforeIndex ?? 1}
                    />
                  </div>
                  <div className="rule-diff-side is-after">
                    <span className="rule-diff-side-label">{toLabel}</span>
                    <RuleDiffCompactLine
                      rule={entry.afterRule}
                      family={family}
                      index={entry.afterIndex ?? 1}
                    />
                  </div>
                </div>
              ) : null}
            </li>
          );
        })}
      </ul>
    </div>
  );
}

/**
 * Compact indexed list of a single rule snapshot (used inside 3-way conflict comparison).
 */
export function PayloadRuleSnapshotList({
  family,
  rules,
  emptyLabel,
}: {
  family: GatewayFamilyMeta;
  rules: unknown[];
  emptyLabel?: string;
}) {
  if (!rules.length) {
    return <p className="detail">{emptyLabel ?? c('ruleEmpty')}</p>;
  }
  return (
    <div className="rule-snapshot-list">
      {rules.map((rule, idx) => (
        <RuleDiffCompactLine key={idx} rule={rule} family={family} index={idx + 1} />
      ))}
    </div>
  );
}
