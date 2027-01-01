import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type { AnalyticsWrappedSummaryResponse } from '@/services/api/usageService';
import type { SharePosterPalette } from '@/shared/sharing/types';
import { useActReveal, useOnceCountUp } from '../hooks/useActMotion';
import {
  computeReconciledCostLeverage,
  formatCompactTokens,
  formatFloorPercent,
  formatUsdAtPrecision,
} from '../model/scenes';
import styles from '../WrappedPage.module.scss';

export interface CacheLeverageActProps {
  summary: AnalyticsWrappedSummaryResponse;
  palette: SharePosterPalette;
  reducedMotion?: boolean;
  nextCue?: ReactNode;
}

export function CacheLeverageAct({
  summary,
  palette,
  reducedMotion = false,
  nextCue,
}: CacheLeverageActProps) {
  const { t, i18n } = useTranslation();
  const { ref: sectionRef, revealed } = useActReveal(reducedMotion);
  const totals = summary.totals;
  const lever = computeReconciledCostLeverage(summary);
  const pricedPctStr = formatFloorPercent(summary.pricing_truth.priced_ratio, 2);
  const progress = useOnceCountUp(revealed, reducedMotion || !lever.hasPositiveSaving, 740);

  const decimals =
    lever.uncachedExact !== null
      ? lever.uncachedExact >= 1000
        ? 0
        : lever.uncachedExact >= 10
          ? 1
          : 2
      : 2;
  const settled = progress === 1;
  // Reconcile the display at every frame, not just at the final amounts.
  const scale = 10 ** decimals;
  const actualFrame = Math.round((lever.actualExact ?? 0) * (progress ?? 0) * scale);
  const savingFrame = Math.round((lever.savingExact ?? 0) * (progress ?? 0) * scale);
  const uncachedDisplay = settled
    ? lever.uncachedText
    : progress === null ? '—' : formatUsdAtPrecision((actualFrame + savingFrame) / scale, decimals);
  const actualDisplay = settled
    ? lever.actualText
    : progress === null ? '—' : formatUsdAtPrecision(actualFrame / scale, decimals);
  const savingDisplay = settled
    ? lever.savingText
    : progress === null ? '—' : formatUsdAtPrecision(savingFrame / scale, decimals);
  const anatomyItems: Array<{ label: string; value: number; color: string }> = [
    {
      label: t('wrapped.anat_cache_read'),
      value: totals.cache_read_tokens,
      color: palette.prismEmerald,
    },
    {
      label: t('wrapped.anat_uncached_input'),
      value: totals.uncached_input_tokens,
      color: palette.prismCore,
    },
    {
      label: t('wrapped.anat_reasoning'),
      value: totals.reasoning_tokens,
      color: palette.prismViolet,
    },
    {
      label: t('wrapped.anat_regular_output'),
      value: totals.regular_output_tokens,
      color: palette.prismAmber,
    },
    {
      label: t('wrapped.anat_cache_creation'),
      value: totals.cache_creation_tokens,
      color: palette.prismRose,
    },
  ];
  const anatomyTotal = Math.max(
    1,
    anatomyItems.reduce((acc, item) => acc + item.value, 0)
  );

  const totalOutput = totals.reasoning_tokens + totals.regular_output_tokens;
  const reasoningPct = totalOutput > 0 ? (totals.reasoning_tokens / totalOutput) * 100 : 0;
  const longCtxPct = (totals.long_context_ratio ?? 0) * 100;

  return (
    <section
      ref={sectionRef}
      id="act-leverage"
      className={styles.chapter}
      data-in-view={revealed ? 'true' : 'false'}
      aria-labelledby="act-leverage-title"
    >
      <div className={styles.actHeader}>
        <div>
          <div className={styles.actKicker}>04 · {t('wrapped.act04_kicker')}</div>
          <h2 id="act-leverage-title" className={styles.actTitle}>
            {t('wrapped.act04_title')}
          </h2>
          <p className={styles.actLead}>{t('wrapped.act04_lead')}</p>
        </div>
        <div className={styles.actMetaStamp}>
          {t('wrapped.priced_coverage_stamp', { pct: pricedPctStr })}
          <br />
          {lever.unavailableReason === 'unpriced'
            ? t('wrapped.pricing_unavailable_short')
            : lever.unavailableReason === 'zero_cost'
              ? t('wrapped.pricing_zero_cost_short')
              : t('wrapped.pricing_basis_label')}
        </div>
      </div>

      <div className={styles.plate}>
        {lever.available && lever.hasPositiveSaving ? (
          <>
            <div className={styles.leverEquation}>
              <div className={styles.leverBox}>
                <div className={styles.leverLbl}>{t('wrapped.lever_uncached_label')}</div>
                <div className={styles.leverNum}>{uncachedDisplay}</div>
                <div className={styles.leverSub}>{t('wrapped.lever_uncached_sub')}</div>
              </div>

              <div className={styles.leverOp} aria-hidden="true">
                −
              </div>

              <div className={styles.leverBox}>
                <div className={styles.leverLbl}>{t('wrapped.lever_actual_label')}</div>
                <div className={styles.leverNum}>{actualDisplay}</div>
                <div className={styles.leverSub}>{t('wrapped.lever_actual_sub')}</div>
              </div>

              <div className={styles.leverOp} aria-hidden="true">
                =
              </div>

              <div className={`${styles.leverBox} ${styles.leverBoxSaving}`}>
                <div className={styles.leverLbl}>{t('wrapped.lever_saving_label')}</div>
                <div className={`${styles.leverNum} ${styles.leverNumSaving}`}>
                  {savingDisplay}
                </div>
                <div className={styles.leverSub}>
                  {lever.efficiencyMultiple
                    ? t('wrapped.lever_saving_multiple', {
                        multiple: lever.efficiencyMultiple.toFixed(1),
                        pct: lever.savedPct.toFixed(1),
                      })
                    : t('wrapped.lever_saving_pct_only', { pct: lever.savedPct.toFixed(1) })}
                </div>
              </div>
            </div>

            <div className={styles.scaleBarWrap}>
              <div className={styles.scaleBarTrack}>
                <div
                  className={styles.scalePaid}
                  style={{ width: `${Math.max(12, Math.min(82, lever.paidPct))}%` }}
                >
                  {t('wrapped.scale_paid_label', { pct: lever.paidPct.toFixed(1) })}
                </div>
                <div className={styles.scaleSaved}>
                  <span className={styles.scaleSavedPill}>
                    {t('wrapped.scale_saved_label', {
                      pct: lever.savedPct.toFixed(1),
                      saving: lever.savingText,
                    })}
                  </span>
                </div>
              </div>
            </div>
          </>
        ) : lever.available && lever.actualText ? (
          <div className={styles.leverUnavailable}>
            <div className={styles.leverUnavailableTitle}>
              {t('wrapped.lever_no_cache_saving_title', { cost: lever.actualText })}
            </div>
            <div className={styles.leverUnavailableDesc}>
              {t('wrapped.lever_no_cache_saving_desc')}
            </div>
          </div>
        ) : lever.unavailableReason === 'zero_cost' ? (
          <div className={styles.leverUnavailable}>
            <div className={styles.leverUnavailableTitle}>
              {t('wrapped.lever_zero_cost_title')}
            </div>
            <div className={styles.leverUnavailableDesc}>
              {t('wrapped.lever_zero_cost_desc', { pct: pricedPctStr })}
            </div>
          </div>
        ) : (
          <div className={styles.leverUnavailable}>
            <div className={styles.leverUnavailableTitle}>
              {t('wrapped.lever_unpriced_title')}
            </div>
            <div className={styles.leverUnavailableDesc}>
              {t('wrapped.lever_unpriced_desc', { pct: pricedPctStr })}
            </div>
          </div>
        )}

        <div className={styles.anatomyGrid}>
          <div>
            <div className={styles.anatomyHeader}>
              <span>{t('wrapped.token_anatomy_title')}</span>
              <span>{t('wrapped.token_anatomy_denominator')}</span>
            </div>
            <div className={styles.anatomyList}>
              {anatomyItems.map((item, idx) => {
                const pct = (item.value / anatomyTotal) * 100;
                const pctStr = pct >= 1 ? `${pct.toFixed(1)}%` : `${pct.toFixed(2)}%`;
                return (
                  <div key={item.label} className={styles.anatRow}>
                    <span className={styles.anatLabel}>{item.label}</span>
                    <div className={styles.anatBarBg}>
                      <div
                        className={styles.anatBarFill}
                        style={{
                          width: `${item.value > 0 ? Math.max(1.5, pct) : 0}%`,
                          background: item.color,
                          transitionDelay: reducedMotion ? undefined : `${idx * 70}ms`,
                        }}
                      />
                    </div>
                    <span className={styles.anatVal}>
                      {formatCompactTokens(item.value, i18n.language)}{' '}
                      <span className={styles.anatPct}>({pctStr})</span>
                    </span>
                  </div>
                );
              })}
            </div>
          </div>

          <div className={styles.reasoningCard}>
            <div className={styles.leverLbl}>{t('wrapped.reasoning_ratio_label')}</div>
            <div className={styles.reasoningBig}>{reasoningPct.toFixed(1)}%</div>
            <div className={styles.reasoningDesc}>
              {t('wrapped.reasoning_ratio_desc', {
                reasoning: formatCompactTokens(totals.reasoning_tokens, i18n.language),
                regular: formatCompactTokens(totals.regular_output_tokens, i18n.language),
                longCtx: longCtxPct.toFixed(1),
              })}
            </div>
          </div>
        </div>

        {lever.available ? (
          <div className={styles.truthFootnote}>
            {t('wrapped.pricing_truth_footnote', { pct: pricedPctStr })}
          </div>
        ) : null}
      </div>
      {nextCue}
    </section>
  );
}
