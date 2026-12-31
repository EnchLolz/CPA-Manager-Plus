import { describe, expect, it } from 'vitest';
import enLocale from '@/i18n/locales/en.json';
import ruLocale from '@/i18n/locales/ru.json';
import zhCNLocale from '@/i18n/locales/zh-CN.json';
import zhTWLocale from '@/i18n/locales/zh-TW.json';
import { resolveSelfUpdateErrorGuidance } from './updateErrorClassifier';

const mockT = (key: string, options?: Record<string, unknown>) => {
  if (!options || Object.keys(options).length === 0) return key;
  const serialized = Object.entries(options)
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([k, v]) => `${k}=${String(v)}`)
    .join(',');
  return `${key}[${serialized}]`;
};

describe('resolveSelfUpdateErrorGuidance', () => {
  it('maps download_failed and integrity/busy slot errors to dedicated localized keys', () => {
    expect(resolveSelfUpdateErrorGuidance('download_failed', 'download_failed', mockT)).toEqual({
      text: 'manager_updates.slot_error_download_failed[code=download_failed,message=download_failed]',
      suggestManualUpgrade: false,
    });
    expect(resolveSelfUpdateErrorGuidance('archive_invalid', 'archive_invalid', mockT)).toEqual({
      text: 'manager_updates.slot_error_archive_invalid[code=archive_invalid,message=archive_invalid]',
      suggestManualUpgrade: false,
    });
    expect(resolveSelfUpdateErrorGuidance('sha256_mismatch', '', mockT)).toEqual({
      text: 'manager_updates.slot_error_sha256_mismatch[code=sha256_mismatch,message=sha256_mismatch]',
      suggestManualUpgrade: false,
    });
    expect(resolveSelfUpdateErrorGuidance('archive_too_large', '', mockT)).toEqual({
      text: 'manager_updates.slot_error_archive_too_large[code=archive_too_large,message=archive_too_large]',
      suggestManualUpgrade: false,
    });
    expect(resolveSelfUpdateErrorGuidance('slot_busy', '', mockT)).toEqual({
      text: 'manager_updates.slot_error_slot_busy[code=slot_busy,message=slot_busy]',
      suggestManualUpgrade: false,
    });
  });

  it('populates detail when a mapped slot error carries a distinct diagnostic message and omits it otherwise', () => {
    expect(
      resolveSelfUpdateErrorGuidance('download_failed', 'github.com: HTTP 502', mockT)
    ).toEqual({
      text: 'manager_updates.slot_error_download_failed[code=download_failed,message=github.com: HTTP 502]',
      detail: 'github.com: HTTP 502',
      suggestManualUpgrade: false,
    });
    expect(
      resolveSelfUpdateErrorGuidance(
        'archive_invalid',
        '  size mismatch: expected 1024 bytes, got 512  ',
        mockT
      )
    ).toEqual({
      text: 'manager_updates.slot_error_archive_invalid[code=archive_invalid,message=size mismatch: expected 1024 bytes, got 512]',
      detail: 'size mismatch: expected 1024 bytes, got 512',
      suggestManualUpgrade: false,
    });
    const blankDetail = resolveSelfUpdateErrorGuidance('download_failed', '   ', mockT);
    expect(blankDetail).toEqual({
      text: 'manager_updates.slot_error_download_failed[code=download_failed,message=download_failed]',
      suggestManualUpgrade: false,
    });
    expect('detail' in blankDetail).toBe(false);
  });

  it('maps async activation error codes to dedicated guidance and manual-upgrade hints', () => {
    expect(resolveSelfUpdateErrorGuidance('gateway_timeout', '', mockT)).toEqual({
      text: 'manager_updates.slot_error_gateway_timeout[code=gateway_timeout,message=gateway_timeout]',
      suggestManualUpgrade: false,
    });
    expect(resolveSelfUpdateErrorGuidance('snapshot_failed', 'snapshot failed', mockT)).toEqual({
      text: 'manager_updates.slot_error_snapshot_failed[code=snapshot_failed,message=snapshot failed]',
      detail: 'snapshot failed',
      suggestManualUpgrade: false,
    });
    expect(
      resolveSelfUpdateErrorGuidance(
        'manager_restarted_before_handoff',
        'manager restarted before handoff',
        mockT
      )
    ).toEqual({
      text: 'manager_updates.slot_error_manager_restarted_before_handoff[code=manager_restarted_before_handoff,message=manager restarted before handoff]',
      detail: 'manager restarted before handoff',
      suggestManualUpgrade: false,
    });
    expect(resolveSelfUpdateErrorGuidance('activation_budget_exceeded', '', mockT)).toEqual({
      text: 'manager_updates.slot_error_activation_budget_exceeded[code=activation_budget_exceeded,message=activation_budget_exceeded]',
      suggestManualUpgrade: true,
    });
    expect(resolveSelfUpdateErrorGuidance('activation_state_corrupt', '', mockT)).toEqual({
      text: 'manager_updates.slot_error_activation_state_corrupt[code=activation_state_corrupt,message=activation_state_corrupt]',
      suggestManualUpgrade: true,
    });
    expect(
      resolveSelfUpdateErrorGuidance(
        'activation_state_persist_failed',
        'failed to persist activation handoff intent',
        mockT
      )
    ).toEqual({
      text: 'manager_updates.slot_error_activation_state_persist_failed[code=activation_state_persist_failed,message=failed to persist activation handoff intent]',
      detail: 'failed to persist activation handoff intent',
      suggestManualUpgrade: false,
    });
    expect(
      resolveSelfUpdateErrorGuidance(
        'service_shutting_down',
        'manager is shutting down and cannot accept new slot activations',
        mockT
      )
    ).toEqual({
      text: 'manager_updates.slot_error_service_shutting_down[code=service_shutting_down,message=manager is shutting down and cannot accept new slot activations]',
      detail: 'manager is shutting down and cannot accept new slot activations',
      suggestManualUpgrade: false,
    });
  });

  it('uses code-only fallback when an unmapped error has no distinct message', () => {
    expect(resolveSelfUpdateErrorGuidance('unexpected_failure', '', mockT)).toEqual({
      text: 'manager_updates.slot_error_failed_code_only[code=unexpected_failure]',
      suggestManualUpgrade: false,
    });
    expect(
      resolveSelfUpdateErrorGuidance('unexpected_failure', 'unexpected_failure', mockT)
    ).toEqual({
      text: 'manager_updates.slot_error_failed_code_only[code=unexpected_failure]',
      suggestManualUpgrade: false,
    });
    expect(resolveSelfUpdateErrorGuidance('', '', mockT)).toEqual({
      text: 'manager_updates.slot_error_failed_code_only[code=request_failed]',
      suggestManualUpgrade: false,
    });
    expect(resolveSelfUpdateErrorGuidance('', 'request_failed', mockT)).toEqual({
      text: 'manager_updates.slot_error_failed_code_only[code=request_failed]',
      suggestManualUpgrade: false,
    });
  });

  it('ignores prototype property names as error codes', () => {
    expect(resolveSelfUpdateErrorGuidance('toString', '', mockT)).toEqual({
      text: 'manager_updates.slot_error_failed_code_only[code=toString]',
      suggestManualUpgrade: false,
    });
    expect(resolveSelfUpdateErrorGuidance('constructor', 'unexpected detail', mockT)).toEqual({
      text: 'manager_updates.slot_error_failed[code=constructor,message=unexpected detail]',
      suggestManualUpgrade: false,
    });
  });

  it('includes both message and code without a duplicate detail field when an unmapped error carries distinct detail', () => {
    const res = resolveSelfUpdateErrorGuidance('internal_error', 'disk full', mockT);
    expect(res).toEqual({
      text: 'manager_updates.slot_error_failed[code=internal_error,message=disk full]',
      suggestManualUpgrade: false,
    });
    expect('detail' in res).toBe(false);
  });

  it('defines all self-update slot error keys across en, zh-CN, zh-TW, and ru locales', () => {
    const requiredKeys = [
      'slot_error_failed',
      'slot_error_failed_code_only',
      'slot_error_signature_invalid',
      'slot_error_min_base_epoch',
      'slot_error_trial_hold',
      'slot_error_launcher_unavailable',
      'slot_error_version_conflict',
      'slot_error_slot_conflict',
      'slot_error_download_failed',
      'slot_error_archive_invalid',
      'slot_error_sha256_mismatch',
      'slot_error_archive_too_large',
      'slot_error_slot_busy',
      'slot_error_gateway_timeout',
      'slot_error_snapshot_failed',
      'slot_error_manager_restarted_before_handoff',
      'slot_error_activation_budget_exceeded',
      'slot_error_activation_state_corrupt',
      'slot_error_activation_state_persist_failed',
      'slot_error_service_shutting_down',
      'slot_activation_phase_accepted',
      'slot_activation_phase_quiescing',
      'slot_activation_phase_snapshotting',
      'slot_activation_phase_verifying_snapshot',
      'slot_activation_phase_activating',
      'slot_activation_elapsed',
      'slot_activation_observation_degraded',
      'slot_activation_collector_risk',
    ] as const;

    const locales = [
      ['en', enLocale.manager_updates],
      ['zh-CN', zhCNLocale.manager_updates],
      ['zh-TW', zhTWLocale.manager_updates],
      ['ru', ruLocale.manager_updates],
    ] as const;

    for (const [name, dict] of locales) {
      for (const key of requiredKeys) {
        const value = dict[key];
        expect(typeof value, `${name}.manager_updates.${key} must be a string`).toBe('string');
        expect(value.trim().length, `${name}.manager_updates.${key} must be non-empty`).toBeGreaterThan(0);
      }
    }
  });
});
