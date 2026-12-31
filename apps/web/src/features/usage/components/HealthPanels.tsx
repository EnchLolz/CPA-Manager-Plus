import { useCallback, useMemo } from 'react';
import type { ActivityData, UsageMetricsState } from '../hooks/useUsageMetrics';
import {
  averageAtOnce,
  cacheHitRate,
  describeFailures,
  failureRate,
  firstTokenMs,
  formatRate,
  healthByBucket,
  latencyMs,
  sumHours,
} from '../model/healthModel';
import {
  formatCost,
  formatCount,
  formatInteger,
  formatLatency,
  type UsageRange,
} from '../model/usageModel';
import type { LiveUsage, UsageRequest } from '../services/usageMetricsApi';
import { HealthPanel } from './HealthPanel';
import { SplitBar } from './SplitBar';
import styles from '../UsagePage.module.scss';

const percentAxis = (value: number) => `${Math.round(value * 100)}%`;
const secondsAxis = (value: number) => `${Number((value / 1000).toFixed(1))}s`;

interface HealthPanelsProps {
  activity: ActivityData;
  request: UsageRequest;
  buckets: number[];
  range: UsageRange;
  live: LiveUsage | null;
  failureReasons: UsageMetricsState['failureReasons'];
  locale: string;
}

/** How the system behaved in the range: load, speed, caching and failures. */
export function HealthPanels({
  activity,
  request,
  buckets,
  range,
  live,
  failureReasons,
  locale,
}: HealthPanelsProps) {
  const { total, points } = useMemo(() => {
    const hours = activity.hours.filter((hour) => hour.start_ms >= request.fromMs);
    return { total: sumHours(hours), points: healthByBucket(hours, buckets, range) };
  }, [activity.hours, buckets, range, request.fromMs]);
  const series = useMemo(
    () => ({
      peak: points.map((p) => p.peak),
      latency: points.map(latencyMs),
      cache: points.map(cacheHitRate),
      failures: points.map(failureRate),
    }),
    [points]
  );
  const cacheAxis = useMemo(() => {
    const known = series.cache.filter((rate): rate is number => rate !== null);
    return { min: Math.max(0, Math.floor(Math.min(1, ...known) * 5 - 0.001) / 5), max: 1 };
  }, [series.cache]);

  const calls = useCallback((i: number) => `${formatInteger(points[i].calls)} requests`, [points]);
  const saved = useCallback((i: number) => `${formatCost(points[i].cacheSavings)} saved`, [points]);
  const failed = useCallback(
    (i: number) =>
      `${formatInteger(points[i].failures)} of ${formatInteger(points[i].calls)} requests`,
    [points]
  );

  const shared = { buckets, range, locale };
  const reasons = failureReasons?.range === range ? describeFailures(failureReasons.reasons) : null;
  const firstToken = firstTokenMs(total);
  const average = averageAtOnce(total, request.toMs - request.fromMs);

  return (
    <div className={styles.panels}>
      <HealthPanel
        {...shared}
        title="Requests at once"
        value={formatInteger(total.peak)}
        note={`at the busiest moment, ${average.toFixed(average < 10 ? 1 : 0)} on average`}
        values={series.peak}
        detail={calls}
        format={formatInteger}
        kind="line"
      >
        <p className={styles.panelNote}>
          {live
            ? `Last ${live.window_minutes} minutes: ${(live.calls / live.window_minutes).toFixed(1)} requests and ${formatCount(live.tokens / live.window_minutes)} tokens a minute`
            : ' '}
        </p>
      </HealthPanel>
      <HealthPanel
        {...shared}
        title="Latency"
        value={formatLatency(latencyMs(total))}
        note="on average"
        values={series.latency}
        detail={calls}
        format={formatLatency}
        formatAxis={secondsAxis}
        kind="line"
      >
        <p className={styles.panelNote}>
          {firstToken === null ? ' ' : `First token after ${formatLatency(firstToken)} on average`}
        </p>
      </HealthPanel>
      <HealthPanel
        {...shared}
        title="Cache hit rate"
        value={formatRate(cacheHitRate(total))}
        note="of input read from cache"
        values={series.cache}
        detail={activity.costUnavailable ? undefined : saved}
        format={formatRate}
        formatAxis={percentAxis}
        axis={cacheAxis}
        kind="line"
      >
        {!activity.costUnavailable && total.cacheSavings > 0 && (
          <SplitBar
            title={`${formatCost(total.cacheSavings)} saved`}
            note={`${formatCost(total.cost + total.cacheSavings)} without caching`}
            format={formatCost}
            tone="accent"
            parts={[
              { label: 'Paid', value: total.cost },
              { label: 'Saved', value: total.cacheSavings },
            ]}
          />
        )}
      </HealthPanel>
      <HealthPanel
        {...shared}
        title="Failure rate"
        value={formatRate(failureRate(total))}
        note={`${formatInteger(total.failures)} of ${formatInteger(total.calls)} requests`}
        values={series.failures}
        detail={failed}
        format={formatRate}
        formatAxis={percentAxis}
        kind="bar"
        tone="bad"
      >
        {reasons === null ? (
          <p className={styles.panelNote}>Reading why requests failed</p>
        ) : (
          reasons.length > 0 && (
            <SplitBar
              title="Why they failed"
              format={formatInteger}
              tone="bad"
              strongestFirst
              parts={reasons}
            />
          )
        )}
      </HealthPanel>
    </div>
  );
}
