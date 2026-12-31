import { describe, expect, it, vi } from 'vitest';
import { formatCompactRequests, formatCompactTokens } from '../../model/scenes';
import zhCN from '@/i18n/locales/zh-CN.json';
import zhTW from '@/i18n/locales/zh-TW.json';
import en from '@/i18n/locales/en.json';
import ru from '@/i18n/locales/ru.json';
import type {
  AnalyticsWrappedHighlightsResponse,
  AnalyticsWrappedSummaryResponse,
} from '@/services/api/usageService';
import {
  renderSceneShareCardCanvas,
  type PublicShareOptions,
} from '../afterEnterExport';
import {
  REEL_DURATION_SEC,
  REEL_HEIGHT,
  REEL_WIDTH,
  renderHighlightReelFrame,
} from '../afterEnterReel';
import { AFTER_ENTER_SCENES, buildAfterEnterModel } from '../storyModel';

function makeFixtureModel() {
  const summary: AnalyticsWrappedSummaryResponse = {
    snapshot: {
      generated_at_ms: Date.now(),
      mode: 'calendar_year',
      year: 2026,
      from_ms: Date.UTC(2026, 0, 1),
      to_ms: Date.UTC(2026, 11, 31),
      from_date: '2026-01-01',
      to_date: '2026-12-31',
      timezone: 'Asia/Shanghai',
      timezone_subhour_approximated: false,
      scope_kind: 'instance',
      scope_label: 'instance',
    },
    coverage: {
      source: 'cube',
      cube_ready: true,
      pre_cube_deleted_history: false,
      historical_banding_partial: false,
      raw_deleted_event_count: 0,
      first_stored_ms: Date.UTC(2026, 10, 4),
      window_days: 365,
      active_span_days: 50,
      is_partial_year: false,
      incomplete: false,
      limitations: [],
    },
    pricing_truth: {
      basis: 'current_price_snapshot',
      pricing_unavailable: false,
      priced_requests: 320000,
      total_requests: 320000,
      priced_ratio: 1,
      unpriced_requests: 0,
      historical_banding_partial: false,
    },
    totals: {
      requests: 320000,
      success_requests: 318000,
      failed_requests: 2000,
      success_rate_pct: 99.4,
      total_tokens: 53_460_000_000,
      uncached_input_tokens: 3_250_000_000,
      cache_read_tokens: 46_750_000_000,
      cache_creation_tokens: 0,
      regular_output_tokens: 2_800_000_000,
      reasoning_tokens: 660_000_000,
      long_context_input_tokens: 15_000_000_000,
      long_context_ratio: 0.3,
      active_days: 50,
      longest_streak_days: 22,
      longest_streak_from: '2026-11-10',
      longest_streak_to: '2026-12-01',
      peak_day_date: '2026-12-15',
      peak_day_tokens: 3_750_000_000,
      peak_hour: 15,
      night_share_pct: 12,
      weekend_share_pct: 25,
      estimated_cost_usd: 18799,
      estimated_cache_net_saving_usd: 109789,
      cache_hit_ratio: 0.935,
      avg_latency_ms: 1200,
      avg_ttft_ms: 350,
      avg_stream_tps: 88,
    },
    hourly_activity: [[348, 15, 900_000_000, 4200, 0]],
    daily_series: [
      {
        date: '2026-11-04',
        day_idx: 307,
        tokens: 800_000_000,
        calls: 5000,
        dominant_model_idx: 0,
        by_model: [800_000_000, 0, 0, 0, 0, 0, 0],
      },
      {
        date: '2026-12-15',
        day_idx: 348,
        tokens: 3_750_000_000,
        calls: 19000,
        dominant_model_idx: 0,
        by_model: [3_750_000_000, 0, 0, 0, 0, 0, 0],
      },
    ],
    hourly_distribution: Array.from({ length: 24 }, (_, h) => (h === 15 ? 8000 : 1200)),
    hourly_tokens: Array.from({ length: 24 }, (_, h) => (h === 15 ? 400_000_000 : 10_000_000)),
    months: [],
    models: [
      {
        name: 'gemini-4-neon-xhigh',
        tokens: 15_700_000_000,
        calls: 45_000,
        share_pct: 29.4,
        estimated_cost_usd: 9000,
        unpriced_requests: 0,
        first_day: '2026-11-04',
        last_day: '2026-12-28',
        long_context_tokens: 5_000_000_000,
      },
    ],
    reigns: [],
    providers: [],
    gateway_shield: {
      distinct_providers: 10,
      distinct_credentials: 24,
      distinct_api_keys: 5,
      success_rate_pct: 99.4,
      avg_ttft_ms: 350,
      avg_stream_tps: 88,
    },
    available_years: [2026],
  };

  const highlights: AnalyticsWrappedHighlightsResponse = {
    snapshot: summary.snapshot,
    coverage: {
      mode: 'raw',
      fact_requests: 320000,
      retained_requests: 320000,
      retention_start_ms: Date.UTC(2026, 10, 4),
      is_truncated_by_retention: false,
      truncated_by_work_limit: false,
      incomplete: false,
      limitations: [],
    },
    clients: [],
    concurrency: {
      peak: 32,
      peak_at_ms: Date.UTC(2026, 10, 11, 7, 20, 0),
      basis: 'request_start_plus_latency_retained_raw',
      sampled_requests: 320000,
    },
    peak_minute_burst: {
      window_start_ms: Date.UTC(2026, 10, 11, 7, 19, 45),
      window_end_ms: Date.UTC(2026, 10, 11, 7, 20, 45),
      peak_at_ms: Date.UTC(2026, 10, 11, 7, 20, 0),
      peak_count: 32,
      total_in_window: 53,
      window_started_count: 50,
      window_overlapping_count: 53,
      traces: [
        {
          offset_ms: 0,
          duration_ms: 20_000,
          ttft_ms: 0,
          model: 'gemini-4-neon-xhigh',
          output_tokens: 400,
          failed: false,
          continues_before: true,
          active_at_peak: true,
        },
      ],
    },
    longest_request: null,
    effort: {
      observed_requests: 0,
      total_success_requests: 0,
      top_effort_requests: 0,
      top_effort_share_pct: 0,
      top_effort_tokens: 0,
      top_effort_token_share_pct: 0,
    },
    substitutions: {
      total_substituted_calls: 0,
      top_pairs: [],
    },
  };

  return buildAfterEnterModel('snap-test', summary, highlights);
}

function makeMockCtx() {
  const texts: string[] = [];
  const grad = { addColorStop: vi.fn() };
  const ctx = {
    fillStyle: '',
    strokeStyle: '',
    lineWidth: 1,
    lineCap: 'butt',
    lineJoin: 'miter',
    globalAlpha: 1,
    globalCompositeOperation: 'source-over',
    font: '',
    textAlign: 'left',
    textBaseline: 'alphabetic',
    shadowColor: '',
    shadowBlur: 0,
    shadowOffsetX: 0,
    shadowOffsetY: 0,
    save: vi.fn(),
    restore: vi.fn(),
    translate: vi.fn(),
    scale: vi.fn(),
    rotate: vi.fn(),
    beginPath: vi.fn(),
    closePath: vi.fn(),
    moveTo: vi.fn(),
    lineTo: vi.fn(),
    quadraticCurveTo: vi.fn(),
    bezierCurveTo: vi.fn(),
    arc: vi.fn(),
    ellipse: vi.fn(),
    roundRect: vi.fn(),
    setLineDash: vi.fn(),
    clip: vi.fn(),
    fill: vi.fn(),
    stroke: vi.fn(),
    fillRect: vi.fn(),
    strokeRect: vi.fn(),
    clearRect: vi.fn(),
    drawImage: vi.fn(),
    measureText: vi.fn((txt: string) => ({ width: String(txt).length * 12 })),
    fillText: vi.fn((txt: string) => {
      texts.push(String(txt));
    }),
    createRadialGradient: vi.fn(() => grad),
    createLinearGradient: vi.fn(() => grad),
  };
  return { ctx: ctx as unknown as CanvasRenderingContext2D, texts };
}

describe('afterEnterReel', () => {
  const baseOpts: PublicShareOptions = {
    includeTokens: false,
    includeModels: false,
    includeDates: false,
    includePricing: false,
    includeMemoryNote: false,
    customTitle: '',
    memoryNote: 'secret launch day note',
    keycapMaterial: 'amber',
    roleTitle: '并行指挥家',
    roleTagline: '32 道光，曾经同时亮起。',
    subRoleTitles: ['回声炼金师'],
    receiptDept: '算力大厅',
    receiptPunchline: '稳健运行',
    language: 'zh-CN',
  };

  it('renders all 5 beats cleanly without throwing and omits redacted private text by default', () => {
    const model = makeFixtureModel();
    const { ctx, texts } = makeMockCtx();

    for (const tSec of [0.3, 0.9, 2.2, 3.8, 4.8, 5.4, 7.3, REEL_DURATION_SEC]) {
      renderHighlightReelFrame(ctx, REEL_WIDTH, REEL_HEIGHT, tSec, model, baseOpts);
    }

    expect(texts).toContain('回车之后');
    expect(texts).toContain('32');
    expect(texts).toContain('并行指挥家');
    expect(texts.some((s) => s.includes('secret launch day note'))).toBe(false);
    expect(texts.some((s) => s.includes('gemini-4-neon-xhigh'))).toBe(false);
    expect(texts.some((s) => s.includes('2026-12-15'))).toBe(false);
  });

  it('includes token scale headline only when includeTokens is explicitly opted in', () => {
    const model = makeFixtureModel();
    const redacted = makeMockCtx();
    renderHighlightReelFrame(redacted.ctx, REEL_WIDTH, REEL_HEIGHT, 2.4, model, baseOpts);
    expect(redacted.texts.some((s) => s.includes('534.6'))).toBe(false);

    const optedIn = makeMockCtx();
    renderHighlightReelFrame(optedIn.ctx, REEL_WIDTH, REEL_HEIGHT, 2.4, model, {
      ...baseOpts,
      includeTokens: true,
    });
    expect(optedIn.texts.some((s) => s.includes('534.6'))).toBe(true);
  });

  it('renders bespoke 1920x1080 scene share cards for every act with CPAMP branding and allowlist privacy', () => {
    const model = makeFixtureModel();
    for (const scene of AFTER_ENTER_SCENES) {
      const { ctx, texts } = makeMockCtx();
      const canvas = {
        width: 0,
        height: 0,
        getContext: () => ctx,
      } as unknown as HTMLCanvasElement;

      renderSceneShareCardCanvas(canvas, model, scene.id, baseOpts);

      expect(canvas.width).toBe(1920);
      expect(canvas.height).toBe(1080);
      expect(texts.some((s) => s.toUpperCase().includes('CPAMP'))).toBe(true);
      expect(texts.some((s) => s.includes('gemini-4-neon-xhigh'))).toBe(false);
      expect(texts.some((s) => s.includes('534.6'))).toBe(false);
      expect(texts.some((s) => s.includes('18,799'))).toBe(false);
      expect(texts.some((s) => s.includes('12月15日'))).toBe(false);
    }

    // Opted-in privacy fields appear cleanly on their respective scenes
    const leadOptIn = makeMockCtx();
    renderSceneShareCardCanvas(
      { width: 0, height: 0, getContext: () => leadOptIn.ctx } as unknown as HTMLCanvasElement,
      model,
      'guess_lead',
      { ...baseOpts, includeModels: true }
    );
    expect(leadOptIn.texts.some((s) => s.includes('gemini-4-neon-xhigh'))).toBe(true);

    const dayOptIn = makeMockCtx();
    renderSceneShareCardCanvas(
      { width: 0, height: 0, getContext: () => dayOptIn.ctx } as unknown as HTMLCanvasElement,
      model,
      'remember_day',
      { ...baseOpts, includeDates: true, includeTokens: true }
    );
    expect(dayOptIn.texts.some((s) => s.includes('12月15日'))).toBe(true);
  });

  it('keeps 100% wrapped_story i18n key parity and compact UI button lengths across all 4 locales', () => {
    const locales: Record<string, Record<string, string>> = {
      'zh-CN': zhCN.wrapped_story,
      'zh-TW': zhTW.wrapped_story,
      en: en.wrapped_story,
      ru: ru.wrapped_story,
    };
    const baseKeys = Object.keys(locales['zh-CN']).sort();

    // Compact UI pill/button slots that must never overflow on desktop or mobile
    const compactBudget: Record<string, number> = {
      prev_act: 10,
      next_act: 10,
      save_this_act: 12,
      mode_auto: 10,
      mode_manual: 10,
      pause: 10,
      resume: 10,
      lens_total: 10,
      lens_cache: 12,
      lens_input: 12,
      lens_output: 12,
      lens_reasoning: 12,
      finale_format_landscape: 14,
      finale_format_portrait: 14,
      finale_format_reel: 14,
      identity_primary_tag: 10,
    };

    const extractVars = (str: string): string[] =>
      Array.from(String(str).matchAll(/\{\{(\w+)\}\}/g))
        .map((m) => m[1])
        .sort();

    for (const [loc, dict] of Object.entries(locales)) {
      const normalizedKeys = Object.keys(dict)
        .filter((k) => !(loc === 'ru' && k.endsWith('_few')))
        .sort();
      expect(normalizedKeys, `key parity for ${loc}`).toEqual(baseKeys);
      for (const [k, v] of Object.entries(dict)) {
        expect(String(v).trim().length, `non-empty ${loc}.${k}`).toBeGreaterThan(0);
        const refKey = loc === 'ru' && k.endsWith('_few') ? k.replace(/_few$/, '_other') : k;
        expect(extractVars(v), `placeholder parity ${loc}.${k}`).toEqual(
          extractVars(locales['zh-CN'][refKey])
        );
      }
      for (const [k, maxLen] of Object.entries(compactBudget)) {
        expect(dict[k].length, `compact UI budget ${loc}.${k}="${dict[k]}"`).toBeLessThanOrEqual(maxLen);
      }
    }
  });

  it('formats extreme trillion-token and massive-request counts concisely without overflowing cards', () => {
    expect(formatCompactTokens(8_920_000_000_000, 'zh-CN')).toBe('8.92 万亿');
    expect(formatCompactTokens(8_920_000_000_000, 'en')).toBe('8.92T');
    expect(formatCompactTokens(8_920_000_000_000, 'ru')).toBe('8.92T');
    expect(formatCompactRequests(98_765_432, 'zh-CN')).toBe('9877万');
    expect(formatCompactRequests(98_765_432, 'en')).toBe('98.8M');
    expect(formatCompactRequests(420, 'zh-CN')).toBe('420');
  });
});
