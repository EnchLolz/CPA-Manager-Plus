import { afterEach, describe, expect, it } from 'vitest';
import { setFullWebLanguage } from './fullweb';
import { adoptGuidanceText, adoptReasonText, adoptText } from './freshAdopt';

// Every reason the backend's closed allowlist can record for an item. The page
// names each one in the operator's language; a code with no sentence falls back
// to a generic line the operator cannot act on, so a missing translation is a
// missing explanation rather than a cosmetic gap.
const RECORDED_REASONS = [
  'runtime_only_credential',
  'not_authorized',
  'manager_owned',
  'value_shape_unsupported',
  'path_unresolved',
  'payload_unresolved',
  'not_uploadable',
  'download_failed',
  'source_unreadable',
  'type_diverged',
  'status_write_failed',
  'status_unverified',
  'verify_mismatch',
  'family_unresolved',
  'adoption_item_name_too_long',
  'adoption_inventory_too_large',
  'reauthenticate_after_adoption',
  'reconfigure_after_adoption',
  'archive_scan_incomplete',
  'archived_or_commented_settings',
  'identity_conflict',
  'destination_refresh_token_diverged',
  // The write outcomes behind `write_failed` and the read-back verdict.
  'cpa_rejected',
  'apply_unknown',
  'destination_unavailable',
  'value_not_canonical',
  'write_failed',
  'readback_failed',
] as const;

const LOCALES = ['en', 'zh-CN', 'zh-TW', 'ru'] as const;

afterEach(async () => {
  await setFullWebLanguage('en');
});

describe('fresh adoption reason copy', () => {
  it('names every recorded reason in all four locales instead of the fallback', async () => {
    for (const language of LOCALES) {
      await setFullWebLanguage(language);
      const fallback = adoptText('reasonFallback');
      for (const reason of RECORDED_REASONS) {
        const sentence = adoptReasonText(reason);
        expect(sentence, `${reason} in ${language}`).not.toBe('');
        expect(sentence, `${reason} in ${language}`).not.toBe(fallback);
      }
    }
  });

  it('writes the tightened write and read-back outcomes distinctly', async () => {
    // These are the failure modes that look like success: a write that did not
    // definitely land, or a read-back that could not prove the copy. Each must
    // say what is unknown rather than collapse into one generic sentence.
    await setFullWebLanguage('en');
    const tightened = [
      'apply_unknown',
      'destination_unavailable',
      'cpa_rejected',
      'value_not_canonical',
      'readback_failed',
    ] as const;
    const sentences = tightened.map((reason) => adoptReasonText(reason));
    expect(new Set(sentences).size).toBe(tightened.length);
  });

  it('gives an unknown write its own next step in every locale', async () => {
    for (const language of LOCALES) {
      await setFullWebLanguage(language);
      const generic = adoptGuidanceText('config_leaf');
      for (const reason of ['apply_unknown', 'write_failed', 'readback_failed'] as const) {
        const guidance = adoptGuidanceText('config_leaf', reason);
        expect(guidance, `${reason} in ${language}`).not.toBe(generic);
        expect(guidance, `${reason} in ${language}`).not.toBe(adoptText('guidanceFallback'));
      }
    }
  });
});
