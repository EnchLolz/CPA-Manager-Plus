import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import type {
  AnalyticsWrappedHighlightsResponse,
  AnalyticsWrappedSummaryResponse,
} from '@/services/api/usageService';
import { useActReveal } from '../hooks/useActMotion';
import {
  formatCompactCount,
  formatCompactTokens,
  formatDurationMs,
  formatFloorPercent,
  formatTimestampInTimezone,
  resolveHighlightsCoverageRatio,
} from '../model/scenes';
import styles from '../WrappedPage.module.scss';

export interface FlightRecorderActProps {
  summary: AnalyticsWrappedSummaryResponse;
  highlights: AnalyticsWrappedHighlightsResponse | null;
  highlightsLoading: boolean;
  highlightsError: string | null;
  reducedMotion?: boolean;
  onRetryHighlights: () => void;
  nextCue?: ReactNode;
}

export function FlightRecorderAct({
  summary,
  highlights,
  highlightsLoading,
  highlightsError,
  reducedMotion = false,
  onRetryHighlights,
  nextCue,
}: FlightRecorderActProps) {
  const { t, i18n } = useTranslation();
  const { ref: sectionRef, revealed } = useActReveal(reducedMotion);

  const tz = summary.snapshot.timezone;
  const coverageRatio = resolveHighlightsCoverageRatio(highlights, summary.totals.requests);
  const retainedStamp = highlightsLoading
    ? t('wrapped.highlights_scanning_short')
    : coverageRatio !== null
      ? t('wrapped.retained_coverage_stamp', { pct: formatFloorPercent(coverageRatio, 2) })
      : t('wrapped.retained_unavailable_stamp');

  const topProviders = summary.providers.slice(0, 5);
  const tailProviders = summary.providers.slice(5);
  const tailProviderShare = tailProviders.reduce((acc, p) => acc + p.share_pct, 0);

  const concurrency = highlights?.concurrency ?? null;
  const longest = highlights?.longest_request ?? null;
  const subTotal = highlights?.substitutions?.total_substituted_calls ?? 0;

  // 16-bar logarithmic concurrency gauge (honest intensity meter, not synthetic traces)
  const peak = concurrency?.peak ?? 0;
  const litCells = peak > 0 ? Math.max(1, Math.min(16, Math.round(Math.log2(peak + 1) * 3.1))) : 0;

  // True proportional TTFT vs generation duration bar
  const rawTtftPct =
    longest && longest.latency_ms > 0
      ? Math.max(0, Math.min(100, (longest.ttft_ms / longest.latency_ms) * 100))
      : 0;
  const gap = rawTtftPct > 0 && rawTtftPct < 100 ? 4 : 0;
  const barWidth = 308 - gap;
  const ttftBarW = (rawTtftPct / 100) * barWidth;
  const genBarX = 6 + ttftBarW + gap;
  const genBarW = barWidth - ttftBarW;

  return (
    <section
      ref={sectionRef}
      id="act-recorder"
      className={styles.chapter}
      data-in-view={revealed ? 'true' : 'false'}
      aria-labelledby="act-recorder-title"
    >
      <div className={styles.actHeader}>
        <div>
          <div className={styles.actKicker}>05 · {t('wrapped.act05_kicker')}</div>
          <h2 id="act-recorder-title" className={styles.actTitle}>
            {t('wrapped.act05_title')}
          </h2>
          <p className={styles.actLead}>{t('wrapped.act05_lead')}</p>
        </div>
        <div className={styles.actMetaStamp}>
          {retainedStamp}
          <br />
          {t('wrapped.providers_count_stamp', {
            count: summary.gateway_shield.distinct_providers,
          })}
        </div>
      </div>

      <div className={styles.recorderGrid}>
        {/* Plate 01 · Peak Concurrency Burst (highlights-backed) */}
        <div className={styles.instrumentPlate}>
          <div className={styles.instHead}>
            <span className={styles.instTag}>01 · {t('wrapped.plate_burst_tag')}</span>
            <span className={styles.instTag}>
              {concurrency?.peak_at_ms
                ? formatTimestampInTimezone(concurrency.peak_at_ms, tz)
                : highlightsLoading
                  ? t('wrapped.highlights_scanning_short')
                  : '—'}
            </span>
          </div>

          {highlightsLoading ? (
            <div className={styles.pendingPlateBody} role="status" aria-live="polite">
              <div className={styles.pendingTitle}>{t('wrapped.highlights_scanning_title')}</div>
              <div className={styles.pendingDesc}>{t('wrapped.highlights_scanning_desc')}</div>
            </div>
          ) : highlightsError ? (
            <div className={styles.pendingPlateBody} role="alert">
              <div className={styles.pendingTitle}>{t('wrapped.highlights_error_title')}</div>
              <div className={styles.pendingDesc}>{highlightsError}</div>
              <div>
                <button type="button" className={styles.ctrlBtn} onClick={onRetryHighlights}>
                  {t('wrapped.retry_highlights')}
                </button>
              </div>
            </div>
          ) : concurrency ? (
            <>
              <div className={styles.instBig}>
                {concurrency.peak}×{' '}
                <span className={styles.instBigUnit}>{t('wrapped.concurrent_streams_unit')}</span>
              </div>
              <div className={styles.gaugeMeterWrap} aria-hidden="true">
                <div className={styles.gaugeCells}>
                  {Array.from({ length: 16 }, (_, idx) => {
                    const barHeightPct = 28 + Math.round(((idx + 1) / 16) * 72);
                    const isLit = idx < litCells;
                    const isPeakBar = isLit && idx >= 12;
                    return (
                      <span
                        key={idx}
                        className={`${styles.gaugeCell} ${
                          isPeakBar
                            ? styles.gaugeCellPeak
                            : isLit
                              ? styles.gaugeCellActive
                              : ''
                        }`}
                        style={{
                          height: `${barHeightPct}%`,
                          animationDelay: reducedMotion ? undefined : `${idx * 65}ms`,
                          transitionDelay: reducedMotion ? undefined : `${idx * 32}ms`,
                        }}
                      />
                    );
                  })}
                </div>
                <div className={styles.gaugeLegend}>
                  <span>1×</span>
                  <span>{t('wrapped.concurrency_gauge_label')}</span>
                  <span>{Math.max(32, concurrency.peak)}×</span>
                </div>
              </div>
              <div className={styles.instDesc}>
                {t('wrapped.plate_burst_desc', {
                  sampled: formatCompactCount(concurrency.sampled_requests),
                  peak: concurrency.peak,
                })}
              </div>
            </>
          ) : (
            <div className={styles.pendingPlateBody}>
              <div className={styles.pendingDesc}>{t('wrapped.highlights_no_raw_events')}</div>
            </div>
          )}
        </div>

        {/* Plate 02 · Deepest Single-Request Marathon (highlights-backed) */}
        <div className={styles.instrumentPlate}>
          <div className={styles.instHead}>
            <span className={styles.instTag}>02 · {t('wrapped.plate_marathon_tag')}</span>
            <span className={styles.instTag}>
              {longest?.at_ms
                ? formatTimestampInTimezone(longest.at_ms, tz)
                : highlightsLoading
                  ? t('wrapped.highlights_scanning_short')
                  : '—'}
            </span>
          </div>

          {highlightsLoading ? (
            <div className={styles.pendingPlateBody} role="status" aria-live="polite">
              <div className={styles.pendingTitle}>{t('wrapped.highlights_scanning_title')}</div>
              <div className={styles.pendingDesc}>{t('wrapped.highlights_scanning_desc')}</div>
            </div>
          ) : highlightsError ? (
            <div className={styles.pendingPlateBody} role="alert">
              <div className={styles.pendingTitle}>{t('wrapped.highlights_error_title')}</div>
              <div className={styles.pendingDesc}>{highlightsError}</div>
              <div>
                <button type="button" className={styles.ctrlBtn} onClick={onRetryHighlights}>
                  {t('wrapped.retry_highlights')}
                </button>
              </div>
            </div>
          ) : longest ? (
            <>
              <div className={styles.instBig}>{formatDurationMs(longest.latency_ms)}</div>
              <svg
                viewBox="0 0 320 118"
                className={styles.marathonSvg}
                role="img"
                aria-label={t('wrapped.plate_marathon_tag')}
              >
                <defs>
                  <linearGradient id="cpampMarathonPulse" x1="0%" y1="0%" x2="100%" y2="0%">
                    <stop offset="0%" stopColor="white" stopOpacity="0" />
                    <stop offset="50%" stopColor="white" stopOpacity="0.65" />
                    <stop offset="100%" stopColor="white" stopOpacity="0" />
                  </linearGradient>
                  <clipPath id="cpampMarathonClip">
                    <rect x="6" y="32" width={ttftBarW} height="26" rx="4" />
                    <rect x={genBarX} y="32" width={genBarW} height="26" rx="4" />
                  </clipPath>
                </defs>
                <rect
                  x="6"
                  y="32"
                  width={ttftBarW}
                  height="26"
                  rx="4"
                  fill="var(--wrapped-prism-amber)"
                  className={styles.marathonBarTtft}
                />
                <rect
                  x={genBarX}
                  y="32"
                  width={genBarW}
                  height="26"
                  rx="4"
                  fill="var(--wrapped-prism-core)"
                  className={styles.marathonBarGen}
                />
                {!reducedMotion ? (
                  <g clipPath="url(#cpampMarathonClip)">
                    <rect
                      x="-80"
                      y="32"
                      width="72"
                      height="26"
                      fill="url(#cpampMarathonPulse)"
                      className={styles.marathonPulseBeam}
                    />
                  </g>
                ) : null}
                <text
                  x="6"
                  y="20"
                  fill="var(--wrapped-ink-amber)"
                  fontFamily="var(--font-mono)"
                  fontSize="10"
                >
                  {t('wrapped.marathon_ttft_short', {
                    sec: (longest.ttft_ms / 1000).toFixed(1),
                    pct: rawTtftPct.toFixed(0),
                  })}
                </text>
                <text
                  x="314"
                  y="20"
                  textAnchor="end"
                  fill="var(--wrapped-ink-core)"
                  fontFamily="var(--font-mono)"
                  fontSize="10"
                >
                  {t('wrapped.marathon_output_short', {
                    count: formatCompactCount(longest.output_tokens),
                  })}
                </text>
                <text
                  x="6"
                  y="80"
                  fill="var(--wrapped-ink-secondary)"
                  fontFamily="var(--font-mono)"
                  fontSize="11"
                >
                  {longest.model}
                </text>
                <text
                  x="6"
                  y="99"
                  fill="var(--wrapped-ink-muted)"
                  fontFamily="var(--font-mono)"
                  fontSize="10"
                >
                  {t('wrapped.reasoning_tokens_inline', {
                    count: formatCompactCount(longest.reasoning_tokens),
                  })}
                </text>
              </svg>
              <div className={styles.instDesc}>
                {t('wrapped.plate_marathon_desc', {
                  model: longest.model,
                  ttft: (longest.ttft_ms / 1000).toFixed(1),
                  output: formatCompactCount(longest.output_tokens),
                  reasoning: formatCompactCount(longest.reasoning_tokens),
                })}
              </div>
            </>
          ) : (
            <div className={styles.pendingPlateBody}>
              <div className={styles.pendingDesc}>{t('wrapped.highlights_no_raw_events')}</div>
            </div>
          )}
        </div>

        {/* Plate 03 · Multi-Route Shield (summary-backed — immediately available!) */}
        <div className={styles.instrumentPlate}>
          <div className={styles.instHead}>
            <span className={styles.instTag}>03 · {t('wrapped.plate_shield_tag')}</span>
            <span className={styles.instTag}>
              {t('wrapped.credentials_success_stamp', {
                credentials: summary.gateway_shield.distinct_credentials,
                rate: summary.totals.success_rate_pct.toFixed(1),
              })}
            </span>
          </div>

          <div className={styles.provList}>
            {topProviders.map((prov, idx) => (
              <div key={prov.name} className={styles.provRow}>
                <span className={styles.provName} title={prov.name}>
                  {prov.name}
                </span>
                <span className={styles.provMeta}>
                  {prov.share_pct.toFixed(1)}%
                  {prov.avg_stream_tps && prov.avg_stream_tps > 0
                    ? ` · ${Math.round(prov.avg_stream_tps)} tok/s`
                    : ''}
                </span>
                <div className={styles.provBar}>
                  <span
                    className={styles.provBarFill}
                    style={{
                      width: `${Math.max(2, prov.share_pct)}%`,
                      transitionDelay: reducedMotion ? undefined : `${idx * 75}ms`,
                    }}
                  />
                </div>
              </div>
            ))}
            {tailProviders.length > 0 ? (
              <div className={styles.provRow}>
                <span className={styles.provName}>
                  {t('wrapped.other_providers_tail', { count: tailProviders.length })}
                </span>
                <span className={styles.provMeta}>{tailProviderShare.toFixed(1)}%</span>
                <div className={styles.provBar}>
                  <span
                    className={styles.provBarFill}
                    style={{
                      width: `${Math.max(2, tailProviderShare)}%`,
                      transitionDelay: reducedMotion ? undefined : `${topProviders.length * 75}ms`,
                    }}
                  />
                </div>
              </div>
            ) : null}
          </div>

          <div className={styles.instDesc}>
            {highlightsLoading
              ? t('wrapped.shield_sub_scanning')
              : subTotal > 0
                ? t('wrapped.shield_sub_note', {
                    count: formatCompactTokens(subTotal, i18n.language),
                  })
                : t('wrapped.shield_no_sub_note')}
          </div>
        </div>
      </div>
      {nextCue}
    </section>
  );
}
