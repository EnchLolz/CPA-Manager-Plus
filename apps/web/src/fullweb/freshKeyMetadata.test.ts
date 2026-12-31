import { describe, expect, it } from 'vitest';
import {
  CUSTOM_CLIENT_KEY_MAX_LENGTH,
  CUSTOM_CLIENT_KEY_MIN_LENGTH,
  effectBlockerTextKey,
  isTerminalKeyOperationOutcome,
  keyDisplayName,
  keyLifecyclePillClass,
  keyLifecycleTextKey,
  keyRuntimePillClass,
  keyRuntimeTextKey,
  maskedPreviewFor,
  maskedPreviewOf,
  mergeRenamedKey,
  validateCustomClientSecret,
  validCustomClientSecret,
  validKey,
  validKeyOperationResult,
  validMask,
  validSavedSecret,
  type Key,
  type KeyOperationResult,
} from './freshKeyMetadata';
// The installation's Key and the keys an adopted CPA already carried are the
// same canonical record, so the page must accept both — and it must accept the
// mask each shape can produce, never a mask the other origin owns.
const workspaceKey: Key = {
  id: 'a'.repeat(32),
  requestId: 'b'.repeat(32),
  maskedPreview: 'cpamp_sk_…1a2b',
  createdAtMs: 1,
  managerState: 'persisted',
  runtimeState: 'not_applied',
  name: '',
  nameRevision: 1,
  lifecycle: 'active',
  origin: 'workspace',
};

const installerKey: Key = { ...workspaceKey, maskedPreview: 'sk-…Z9y8', origin: 'installer' };

// An adopted key keeps the source CPA's own shape: an ellipsis and the last four
// characters, or the ellipsis alone when the secret is too short to mask.
const adoptedKey: Key = { ...workspaceKey, maskedPreview: '…-one', origin: 'adopted' };

describe('validKey', () => {
  it('accepts each origin with the mask its secret shape produces', () => {
    expect(validKey(workspaceKey)).toBe(true);
    expect(validKey(installerKey)).toBe(true);
    expect(validKey(adoptedKey)).toBe(true);
    expect(validKey({ ...adoptedKey, maskedPreview: '…' })).toBe(true);
  });

  it('refuses a partial adopted mask', () => {
    expect(validKey({ ...adoptedKey, maskedPreview: '…-tw' })).toBe(false);
    expect(validKey({ ...adoptedKey, maskedPreview: '…-twox' })).toBe(false);
  });

  it('refuses invalid masks or masks belonging to an incompatible origin', () => {
    expect(validKey({ ...workspaceKey, maskedPreview: 'sk-…Z9y8' })).toBe(true);
    expect(validKey({ ...workspaceKey, maskedPreview: '…1234' })).toBe(true);
    expect(validKey({ ...workspaceKey, maskedPreview: '…' })).toBe(true);
    expect(validKey({ ...installerKey, maskedPreview: '…-one' })).toBe(true);
    expect(validKey({ ...installerKey, maskedPreview: 'cpamp_sk_…1a2b' })).toBe(true);
    expect(validKey({ ...adoptedKey, maskedPreview: 'cpamp_sk_…1a2b' })).toBe(false);
    expect(validKey({ ...adoptedKey, maskedPreview: 'sk-…Z9y8' })).toBe(false);
    expect(validKey({ ...adoptedKey, maskedPreview: 'source-client-one' })).toBe(false);
    expect(validKey({ ...workspaceKey, maskedPreview: '' })).toBe(false);
    expect(validKey({ ...workspaceKey, maskedPreview: '…123' })).toBe(false);
    expect(validKey({ ...workspaceKey, maskedPreview: 'cpamp_sk_…123' })).toBe(false);
    expect(validKey({ ...workspaceKey, maskedPreview: 'cpamp_sk_…ZZZZ' })).toBe(false);
    expect(validKey({ ...workspaceKey, maskedPreview: '…"abc' })).toBe(false);
    expect(validKey({ ...workspaceKey, maskedPreview: '…中文12' })).toBe(false);
    expect(
      validKey({ ...adoptedKey, maskedPreview: 'cpamp_sk_…1a2b', lastRotatedAtMs: 1700000009000 })
    ).toBe(true);
    expect(
      validKey({ ...installerKey, maskedPreview: 'cpamp_sk_…1a2b', lastRotatedAtMs: 1700000009000 })
    ).toBe(true);
  });

  it('refuses an origin outside the closed set', () => {
    expect(validKey({ ...adoptedKey, origin: 'external' as Key['origin'] })).toBe(false);
  });

  it('accepts all five backend runtimeState values and validates optional operationId and effectCode', () => {
    for (const runtimeState of [
      'not_applied',
      'applying',
      'effective_observed',
      'effect_unknown',
      'revoked_observed',
    ] as const) {
      expect(validKey({ ...workspaceKey, runtimeState })).toBe(true);
    }
    expect(validKey({ ...workspaceKey, runtimeState: 'invalid' as Key['runtimeState'] })).toBe(false);
    expect(validKey({ ...workspaceKey, operationId: 'c'.repeat(32) })).toBe(true);
    expect(validKey({ ...workspaceKey, operationId: 'bad-id' })).toBe(false);
    expect(validKey({ ...workspaceKey, effectCode: 'key_operation_unknown' })).toBe(true);
    expect(validKey({ ...workspaceKey, effectCode: 'bad code with spaces' })).toBe(false);
  });

  it('accepts missing lifecycle as valid non-retired and rejects unknown lifecycles', () => {
    expect(validKey({ ...workspaceKey, lifecycle: 'missing' })).toBe(true);
    expect(validKey({ ...workspaceKey, lifecycle: 'superseded' })).toBe(true);
    expect(validKey({ ...workspaceKey, lifecycle: undefined })).toBe(true);
    expect(validKey({ ...workspaceKey, lifecycle: 'retired' as Key['lifecycle'] })).toBe(false);
    expect(keyLifecycleTextKey('active')).toBe('saved');
    expect(keyLifecyclePillClass('active')).toBe('is-saved');
    expect(keyLifecycleTextKey('missing')).toBe('missingLifecycle');
    expect(keyLifecyclePillClass('missing')).toBe('is-pending');
    expect(keyLifecycleTextKey('superseded')).toBe('replaced');
    expect(keyLifecyclePillClass('superseded')).toBe('is-muted');
  });
});

describe('maskedPreviewFor and validSavedSecret', () => {
  it('reproduces the server mask per origin', () => {
    expect(maskedPreviewFor('workspace', 'cpamp_sk_' + 'a'.repeat(64))).toBe('cpamp_sk_…aaaa');
    expect(maskedPreviewFor('installer', 'sk-' + 'B'.repeat(64))).toBe('sk-…BBBB');
    // Four characters are at most a quarter of the secret only from sixteen up.
    expect(maskedPreviewFor('adopted', 'source-client-two')).toBe('…-two');
    expect(maskedPreviewFor('adopted', 'fifteen-chars-1')).toBe('…');
    expect(maskedPreviewFor('adopted', '123456789012345')).toBe('…');
    expect(maskedPreviewFor('adopted', '1234567890123456')).toBe('…3456');
    expect(maskedPreviewFor('adopted', 'has space here')).toBe('');
    expect(maskedPreviewFor('adopted', '')).toBe('');
  });

  it('accepts only the secret the record was made from', () => {
    expect(validSavedSecret(adoptedKey, 'source-client-one')).toBe(true);
    expect(validSavedSecret(adoptedKey, 'source-client-two')).toBe(false);
    expect(validSavedSecret(adoptedKey, maskedPreviewFor('adopted', 'source-client-one'))).toBe(false);
    expect(validSavedSecret(workspaceKey, 'cpamp_sk_' + 'a'.repeat(60) + '1a2b')).toBe(true);
    expect(validSavedSecret(workspaceKey, 'sk-' + 'a'.repeat(64))).toBe(false);
  });

  it('counts characters as the server does for non-ASCII source keys', () => {
    // The server masks by code point and accepts any non-control token.
    const cjk = 'sk-源密钥-0123456789';
    const astral = 'sk-source-key-01😀😀😀😀';
    expect(maskedPreviewFor('adopted', cjk)).toBe('…6789');
    expect(maskedPreviewFor('adopted', astral)).toBe('…😀😀😀😀');
    expect(validKey({ ...adoptedKey, maskedPreview: '…😀😀😀😀' })).toBe(true);
    expect(validSavedSecret({ ...adoptedKey, maskedPreview: '…6789' }, cjk)).toBe(true);
    expect(maskedPreviewFor('adopted', 'x'.repeat(4097))).toBe('');
  });
});

describe('keyDisplayName', () => {
  it('translates the stored default name of an installation or adopted key', () => {
    expect(keyDisplayName(installerKey, 'Installation key', 'Adopted key', 'Unnamed')).toBe(
      'Installation key'
    );
    expect(keyDisplayName(adoptedKey, 'Installation key', 'Adopted key', 'Unnamed')).toBe(
      'Adopted key'
    );
  });

  it('keeps a rename authoritative on every origin', () => {
    expect(
      keyDisplayName({ ...adoptedKey, name: 'edge', nameRevision: 2 }, 'Installation key', 'Adopted key', 'Unnamed')
    ).toBe('edge');
    expect(keyDisplayName(workspaceKey, 'Installation key', 'Adopted key', 'Unnamed')).toBe(
      'Unnamed'
    );
  });
});

describe('validKeyOperationResult and status helpers', () => {
  it('validates add, keeperless revoke, keeper revoke, and replace operations', () => {
    const base: KeyOperationResult = {
      operation: {
        id: '1'.repeat(32),
        targetId: 'a'.repeat(32),
        keeperId: '',
        mode: 'add',
        outcome: 'committed',
        revision: 2,
        steps: [{ name: 'add', state: 'observed', returned: true }],
      },
      runtimeState: 'effective_observed',
      expiresAtMs: 0,
      nextStep: '',
    };
    expect(validKeyOperationResult(base)).toBe(true);
    expect(validKeyOperationResult({ ...base, runtimeState: 'not_applied' })).toBe(true);
    expect(
      validKeyOperationResult({ ...base, runtimeState: 'not_applied', nextStep: 'add' })
    ).toBe(false);
    expect(
      validKeyOperationResult({
        ...base,
        runtimeState: 'not_applied',
        operation: { ...base.operation!, outcome: 'pending' },
      })
    ).toBe(false);
    expect(
      validKeyOperationResult({
        ...base,
        operation: {
          ...base.operation!,
          mode: 'revoke',
          steps: [{ name: 'revoke', state: 'observed', returned: true }],
        },
      })
    ).toBe(true);
    expect(
      validKeyOperationResult({
        ...base,
        operation: {
          ...base.operation!,
          mode: 'revoke',
          keeperId: 'b'.repeat(32),
          steps: [{ name: 'revoke', state: 'observed', returned: true }],
        },
      })
    ).toBe(true);
    expect(
      validKeyOperationResult({
        ...base,
        operation: {
          ...base.operation!,
          mode: 'replace',
          keeperId: 'b'.repeat(32),
          steps: [
            { name: 'add', state: 'observed', returned: true },
            { name: 'revoke', state: 'observed', returned: true },
          ],
        },
      })
    ).toBe(true);
    expect(
      validKeyOperationResult({
        ...base,
        operation: {
          ...base.operation!,
          keeperId: 'b'.repeat(32),
        },
      })
    ).toBe(false);
    expect(
      validKeyOperationResult({
        ...base,
        operation: {
          ...base.operation!,
          outcome: 'committed',
          steps: [{ name: 'add', state: 'unattempted', returned: false }],
        },
      })
    ).toBe(false);
  });

  it('validates aborted operation as strictly unattempted and never effective', () => {
    const abortedBase: KeyOperationResult = {
      operation: {
        id: '1'.repeat(32),
        targetId: 'a'.repeat(32),
        keeperId: 'b'.repeat(32),
        mode: 'replace',
        outcome: 'aborted',
        revision: 2,
        steps: [
          { name: 'add', state: 'unattempted', returned: false },
          { name: 'revoke', state: 'unattempted', returned: false },
        ],
      },
      runtimeState: 'not_applied',
      expiresAtMs: 0,
      nextStep: '',
    };
    expect(validKeyOperationResult(abortedBase)).toBe(true);
    expect(validKeyOperationResult({ ...abortedBase, runtimeState: 'effect_unknown' })).toBe(true);
    expect(validKeyOperationResult({ ...abortedBase, runtimeState: 'effective_observed' })).toBe(false);
    expect(validKeyOperationResult({ ...abortedBase, nextStep: 'add' })).toBe(false);
    expect(
      validKeyOperationResult({
        ...abortedBase,
        operation: {
          ...abortedBase.operation!,
          steps: [
            { name: 'add', state: 'attempted', returned: true },
            { name: 'revoke', state: 'unattempted', returned: false },
          ],
        },
      })
    ).toBe(false);
    expect(isTerminalKeyOperationOutcome('committed')).toBe(true);
    expect(isTerminalKeyOperationOutcome('aborted')).toBe(true);
    expect(isTerminalKeyOperationOutcome('pending')).toBe(false);
    expect(isTerminalKeyOperationOutcome('unknown')).toBe(false);
  });

  it('maps runtime states and effect blocker codes accurately', () => {
    expect(keyRuntimeTextKey('effective_observed')).toBe('runtimeEffectiveObserved');
    expect(keyRuntimePillClass('effective_observed')).toBe('is-effective');
    expect(keyRuntimeTextKey('effect_unknown')).toBe('runtimeEffectUnknown');
    expect(keyRuntimePillClass('effect_unknown')).toBe('is-pending');
    expect(effectBlockerTextKey('external_management_key_rejected')).toBe(
      'effectBlockerExternalRejected'
    );
    expect(effectBlockerTextKey('last_effective_key')).toBe('effectBlockerLastKey');
    expect(effectBlockerTextKey('unrecognized')).toBe('effectBlockerUnknown');
  });
  it('maps custom client key blocker codes accurately', () => {
    expect(effectBlockerTextKey('client_key_invalid')).toBe('customSecretInvalid');
    expect(effectBlockerTextKey('client_key_name_invalid')).toBe('createNameInvalid');
    expect(effectBlockerTextKey('client_key_matches_admin_key')).toBe('customSecretMatchesAdmin');
    expect(effectBlockerTextKey('client_key_duplicate')).toBe('customSecretDuplicate');
    expect(effectBlockerTextKey('client_key_same_as_current')).toBe('customSecretSameAsCurrent');
    expect(effectBlockerTextKey('client_key_retired')).toBe('customSecretRetired');
  });
});

describe('mergeRenamedKey', () => {
  it('preserves effective_observed and revoked_observed when rename returns non-observed runtime without operationId', () => {
    const prevEffective: Key = {
      ...workspaceKey,
      runtimeState: 'effective_observed',
      operationId: '',
      effectCode: '',
    };
    const renamedUnknown: Key = {
      ...prevEffective,
      name: 'Renamed',
      nameRevision: 2,
      runtimeState: 'effect_unknown',
      effectCode: 'stale_code',
    };
    expect(mergeRenamedKey(prevEffective, renamedUnknown)).toEqual({
      ...renamedUnknown,
      runtimeState: 'effective_observed',
      operationId: '',
      effectCode: '',
    });

    const prevRevoked: Key = {
      ...workspaceKey,
      runtimeState: 'revoked_observed',
      operationId: '',
      effectCode: '',
    };
    const renamedNotApplied: Key = {
      ...prevRevoked,
      name: 'Renamed',
      nameRevision: 2,
      runtimeState: 'not_applied',
    };
    expect(mergeRenamedKey(prevRevoked, renamedNotApplied)).toEqual({
      ...renamedNotApplied,
      runtimeState: 'revoked_observed',
      operationId: '',
      effectCode: '',
    });
  });

  it('returns updated directly when operationId is set, identity/lifecycle changed, or previous was not observed', () => {
    const prevEffective: Key = {
      ...workspaceKey,
      runtimeState: 'effective_observed',
    };
    const withOp: Key = {
      ...prevEffective,
      runtimeState: 'effect_unknown',
      operationId: 'c'.repeat(32),
    };
    expect(mergeRenamedKey(prevEffective, withOp)).toBe(withOp);

    const lifecycleChanged: Key = {
      ...prevEffective,
      lifecycle: 'superseded',
      runtimeState: 'not_applied',
    };
    expect(mergeRenamedKey(prevEffective, lifecycleChanged)).toBe(lifecycleChanged);

    const rotatedSameTail: Key = {
      ...prevEffective,
      lastRotatedAtMs: 1795180000000,
      runtimeState: 'effect_unknown',
    };
    expect(mergeRenamedKey(prevEffective, rotatedSameTail)).toBe(rotatedSameTail);

    const prevNotApplied: Key = {
      ...workspaceKey,
      runtimeState: 'not_applied',
    };
    const updatedUnknown: Key = {
      ...prevNotApplied,
      name: 'Renamed',
      runtimeState: 'effect_unknown',
    };
    expect(mergeRenamedKey(prevNotApplied, updatedUnknown)).toBe(updatedUnknown);
  });
});

describe('custom client secret validation and masking', () => {
  it('validates custom secrets strictly without trimming', () => {
    expect(CUSTOM_CLIENT_KEY_MIN_LENGTH).toBe(8);
    expect(CUSTOM_CLIENT_KEY_MAX_LENGTH).toBe(256);

    expect(validateCustomClientSecret('')).toEqual({ valid: false, reason: 'empty' });
    expect(validateCustomClientSecret('short77')).toEqual({ valid: false, reason: 'too_short' });
    expect(validateCustomClientSecret('a'.repeat(257))).toEqual({
      valid: false,
      reason: 'too_long',
    });
    expect(validateCustomClientSecret(' has-space')).toEqual({
      valid: false,
      reason: 'invalid_chars',
    });
    expect(validateCustomClientSecret('has-space ')).toEqual({
      valid: false,
      reason: 'invalid_chars',
    });
    expect(validateCustomClientSecret('has\ttab12')).toEqual({
      valid: false,
      reason: 'invalid_chars',
    });
    expect(validateCustomClientSecret('has\nnewline')).toEqual({
      valid: false,
      reason: 'invalid_chars',
    });
    expect(validateCustomClientSecret('bad"quote12')).toEqual({
      valid: false,
      reason: 'invalid_chars',
    });
    expect(validateCustomClientSecret('sk-中文密钥1234')).toEqual({
      valid: false,
      reason: 'invalid_chars',
    });
    expect(validateCustomClientSecret('your-api-key-1')).toEqual({
      valid: false,
      reason: 'example_key',
    });
    expect(validateCustomClientSecret('your-api-key-2')).toEqual({
      valid: false,
      reason: 'example_key',
    });
    expect(validateCustomClientSecret('your-api-key-3')).toEqual({
      valid: false,
      reason: 'example_key',
    });
    expect(
      validateCustomClientSecret('$2a$10$' + 'a'.repeat(53))
    ).toEqual({ valid: false, reason: 'bcrypt_hash' });
    expect(
      validateCustomClientSecret('$2b$12$' + './A1'.repeat(13) + 'Z')
    ).toEqual({ valid: false, reason: 'bcrypt_hash' });
    expect(
      validateCustomClientSecret('$2y$08$' + '9'.repeat(53))
    ).toEqual({ valid: false, reason: 'bcrypt_hash' });

    expect(validateCustomClientSecret('a'.repeat(8))).toEqual({ valid: true });
    expect(validateCustomClientSecret('a'.repeat(256))).toEqual({ valid: true });
    expect(validateCustomClientSecret('sk-custom_!#$%&*()+=[]{}|;:,.<>?/~')).toEqual({
      valid: true,
    });
    expect(validCustomClientSecret('custom-key-1234')).toBe(true);
    expect(validCustomClientSecret('bad"key12')).toBe(false);
  });

  it('computes and validates masks for custom workspace and rotated keys', () => {
    expect(maskedPreviewOf('cpamp_sk_' + 'a'.repeat(60) + '1a2b')).toBe('cpamp_sk_…1a2b');
    expect(maskedPreviewOf('sk-' + 'B'.repeat(60) + 'Z9y8')).toBe('sk-…Z9y8');
    expect(maskedPreviewOf('short123')).toBe('…');
    expect(maskedPreviewOf('fifteen-char-15')).toBe('…');
    expect(maskedPreviewOf('sixteen-char-123')).toBe('…-123');
    expect(maskedPreviewOf('custom-secret-9876')).toBe('…9876');
    expect(maskedPreviewOf('bad"secret-1234')).toBe('');

    expect(maskedPreviewFor('workspace', 'short123')).toBe('…');
    expect(maskedPreviewFor('workspace', 'custom-secret-9876')).toBe('…9876');
    expect(maskedPreviewFor('adopted', 'custom-secret-9876', true)).toBe('…9876');
    expect(maskedPreviewFor('installer', 'custom-secret-9876', true)).toBe('…9876');
    expect(maskedPreviewFor('installer', 'custom-secret-9876', false)).toBe('…9876');

    expect(validMask('workspace', '…')).toBe(true);
    expect(validMask('workspace', '…9876')).toBe(true);
    expect(validMask('workspace', 'cpamp_sk_…1a2b')).toBe(true);
    expect(validMask('workspace', 'sk-…Z9y8')).toBe(true);
    expect(validMask('adopted', '…9876', true)).toBe(true);
    expect(validMask('workspace', '…123')).toBe(false);
    expect(validMask('workspace', 'cpamp_sk_…123')).toBe(false);
    expect(validMask('workspace', 'cpamp_sk_…ZZZZ')).toBe(false);
    expect(validMask('workspace', 'custom-secret-9876')).toBe(false);

    const shortCustomKey: Key = { ...workspaceKey, maskedPreview: '…' };
    const longCustomKey: Key = { ...workspaceKey, maskedPreview: '…9876' };
    const rotatedCustomAdopted: Key = {
      ...adoptedKey,
      maskedPreview: '…9876',
      lastRotatedAtMs: 1700000009000,
    };
    expect(validKey(shortCustomKey)).toBe(true);
    expect(validKey(longCustomKey)).toBe(true);
    expect(validKey(rotatedCustomAdopted)).toBe(true);
    expect(validSavedSecret(shortCustomKey, 'short123')).toBe(true);
    expect(validSavedSecret(shortCustomKey, 'other123')).toBe(true); // <16 char mask is ellipsis-only
    expect(validSavedSecret(shortCustomKey, 'sixteen-char-1234')).toBe(false);
    expect(validSavedSecret(longCustomKey, 'custom-secret-9876')).toBe(true);
    expect(validSavedSecret(longCustomKey, 'custom-secret-0000')).toBe(false);
    expect(validSavedSecret(rotatedCustomAdopted, 'custom-secret-9876')).toBe(true);
  });

  it('guarantees every non-empty maskedPreviewFor output satisfies validMask, validKey, and validSavedSecret across all origins and rotation states', () => {
    const secrets = [
      'cpamp_sk_' + 'a'.repeat(60) + '1a2b',
      'sk-' + 'B'.repeat(60) + 'Z9y8',
      'short123',
      'fifteen-char-15',
      'sixteen-char-123',
      'custom-secret-9876',
      'a'.repeat(256),
      'sk-源密钥-0123456789',
      'sk-source-key-01😀😀😀😀',
      '',
      'short77',
      'has space',
      'bad"quote12',
      'a'.repeat(257),
      'your-api-key-1',
    ];
    for (const origin of ['workspace', 'installer', 'adopted'] as const) {
      for (const rotated of [false, true]) {
        for (const candidateSecret of secrets) {
          const preview = maskedPreviewFor(origin, candidateSecret, rotated);
          if (!preview) continue;
          expect(validMask(origin, preview, rotated)).toBe(true);
          const candidateKey: Key = {
            ...workspaceKey,
            origin,
            maskedPreview: preview,
            ...(rotated ? { lastRotatedAtMs: 1700000009000 } : {}),
          };
          expect(validKey(candidateKey)).toBe(true);
          expect(validSavedSecret(candidateKey, candidateSecret)).toBe(true);
        }
      }
    }
    expect(maskedPreviewFor('installer', 'cpamp_sk_' + 'a'.repeat(60) + '1a2b', false)).toBe(
      'cpamp_sk_…1a2b'
    );
    expect(validMask('installer', 'cpamp_sk_…1a2b', false)).toBe(true);
  });
});
