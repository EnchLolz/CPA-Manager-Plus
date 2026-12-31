import { describe, expect, it } from 'vitest';
import type { TFunction } from 'i18next';
import { buildRealtimeSourceDisplay } from './realtimeSourceDisplay';

const labels: Record<string, string> = {
  'monitoring.filter_provider': 'Provider',
  'monitoring.column_host': 'Host',
  'monitoring.source': 'Source',
  'monitoring.client_ip': 'Client IP',
  'monitoring.x_forwarded_for_unverified': 'Forwarded chain (unverified)',
  'monitoring.user_agent': 'User-Agent',
};

const t = ((key: string) => labels[key] || key) as TFunction;

const row = {
  account: 'alice@example.com',
  accountMasked: 'ali***@example.com',
  authLabel: 'alice',
  channel: 'codex',
  channelHost: 'api.openai.com',
  clientIp: '192.0.2.10',
  provider: 'codex',
  source: 'alice@example.com',
  sourceMasked: 'ali***@example.com',
  userAgent: 'test-client/1.0',
  xForwardedFor: '203.0.113.5, 198.51.100.8',
};

describe('buildRealtimeSourceDisplay request metadata', () => {
  it('does not render request metadata in masked mode', () => {
    const display = buildRealtimeSourceDisplay(row, t, 'masked');

    expect(display.requestMetadataTitle).toBe('');
    expect(display.title).not.toContain('192.0.2.10');
    expect(display.title).not.toContain('203.0.113.5');
    expect(display.title).not.toContain('test-client/1.0');
  });

  it('renders labeled request metadata in full mode', () => {
    const display = buildRealtimeSourceDisplay(row, t, 'full');

    expect(display.requestMetadataTitle).toBe(
      [
        'Client IP: 192.0.2.10',
        'Forwarded chain (unverified): 203.0.113.5, 198.51.100.8',
        'User-Agent: test-client/1.0',
      ].join('\n')
    );
    expect(display.title).toContain('Client IP: 192.0.2.10');
    expect(display.title).toContain(
      'Forwarded chain (unverified): 203.0.113.5, 198.51.100.8'
    );
    expect(display.title).toContain('User-Agent: test-client/1.0');
  });
});

describe('buildRealtimeSourceDisplay account privacy', () => {
  const distinctSource = {
    ...row,
    authLabel: 'alice@example.com',
    source: 'private@example.com',
    sourceMasked: 'pri***@example.com',
  };

  it('includes only masked account and source values in masked tooltips', () => {
    const display = buildRealtimeSourceDisplay(distinctSource, t, 'masked');

    expect(display.title).toContain(distinctSource.accountMasked);
    expect(display.title).toContain(distinctSource.sourceMasked);
    expect(JSON.stringify(display)).not.toContain(distinctSource.account);
    expect(JSON.stringify(display)).not.toContain(distinctSource.source);
  });

  it('does not fall back to raw identities when masked projections are absent', () => {
    const display = buildRealtimeSourceDisplay(
      { ...distinctSource, accountMasked: '-', sourceMasked: '-', channelHost: '-' },
      t,
      'masked'
    );

    expect(display.primary).toBe('codex');
    expect(JSON.stringify(display)).not.toContain(distinctSource.account);
    expect(JSON.stringify(display)).not.toContain(distinctSource.source);
  });

  it('retains full identities when full mode is explicitly selected', () => {
    const display = buildRealtimeSourceDisplay(distinctSource, t, 'full');

    expect(display.title).toContain(distinctSource.account);
    expect(display.title).toContain(distinctSource.source);
  });
});

describe('buildRealtimeSourceDisplay opaque source priority (#781)', () => {
  it('prefers readable host over k:<fingerprint> opaque source (Case 1)', () => {
    const display = buildRealtimeSourceDisplay(
      {
        source: 'k:0123456789abcdef',
        sourceMasked: 'k:0123456789abcdef',
        channelHost: 'readable.example.com',
        channel: 'codex',
        provider: 'codex',
        account: '',
        accountMasked: '',
        authLabel: '',
      },
      t,
      'masked'
    );

    expect(display.primary).toBe('readable.example.com');
    expect(display.primary).not.toContain('k:0123456789abcdef');
    expect(display.meta).toBe('Provider: codex');
    expect(display.title).toContain('k:0123456789abcdef');
  });

  it('prefers readable account/auth label over h:<64 hex> opaque source (Case 2)', () => {
    const validHash = '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef';
    const display = buildRealtimeSourceDisplay(
      {
        source: `h:${validHash}`,
        sourceMasked: `h:${validHash}`,
        authLabel: 'readable-team-account',
        account: 'readable-team-account',
        accountMasked: 'readable-team-account',
        provider: 'codex',
        channel: 'codex',
        channelHost: '',
      },
      t,
      'masked'
    );

    expect(display.primary).toBe('readable-team-account');
    expect(display.primary).not.toContain('h:');
  });

  it('prefers readable channel/config name over m:<masked> source (Case 3)', () => {
    const display = buildRealtimeSourceDisplay(
      {
        source: 'm:sk-1...cdef',
        sourceMasked: 'm:sk-1...cdef',
        channel: 'custom-production-channel',
        channelHost: '',
        provider: 'codex',
        account: '',
        accountMasked: '',
        authLabel: '',
      },
      t,
      'masked'
    );

    expect(display.primary).toBe('custom-production-channel');
    expect(display.primary).not.toContain('m:sk-1...cdef');
  });

  it('falls back to opaque identity when no readable metadata exists (Case 4)', () => {
    const validHash = '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef';
    const hashFallback = buildRealtimeSourceDisplay(
      {
        source: `h:${validHash}`,
        sourceMasked: `h:${validHash}`,
        channel: '',
        channelHost: '',
        provider: '',
        account: '',
        accountMasked: '',
        authLabel: '',
      },
      t,
      'masked'
    );
    expect(hashFallback.primary).toBe(`h:${validHash}`);

    const keyFallback = buildRealtimeSourceDisplay(
      {
        source: 'k:abcdef0123456789',
        sourceMasked: 'k:abcdef0123456789',
        channel: '',
        channelHost: '',
        provider: '',
        account: '',
        accountMasked: '',
        authLabel: '',
      },
      t,
      'masked'
    );
    expect(keyFallback.primary).toBe('k:abcdef0123456789');

    const maskedFallback = buildRealtimeSourceDisplay(
      {
        source: 'm:sk-1...cdef',
        sourceMasked: 'm:sk-1...cdef',
        channel: '',
        channelHost: '',
        provider: '',
        account: '',
        accountMasked: '',
        authLabel: '',
      },
      t,
      'masked'
    );
    expect(maskedFallback.primary).toBe('m:sk-1...cdef');
  });

  it('preserves non-opaque generic sources in meta when primary is host and provider/account/channel are absent', () => {
    const counterexampleRow = {
      source: 'codex',
      sourceMasked: 'codex',
      channelHost: 'api.example.com',
      channel: '',
      provider: '',
      account: '',
      accountMasked: '',
      authLabel: '',
    };

    const maskedDisplay = buildRealtimeSourceDisplay(counterexampleRow, t, 'masked');
    expect(maskedDisplay.primary).toBe('api.example.com');
    expect(maskedDisplay.meta).toBe('Source: codex');

    const fullDisplay = buildRealtimeSourceDisplay(counterexampleRow, t, 'full');
    expect(fullDisplay.primary).toBe('api.example.com');
    expect(fullDisplay.meta).toBe('Source: codex');

    const redundantHostDisplay = buildRealtimeSourceDisplay(
      {
        ...counterexampleRow,
        source: 'api.example.com',
        sourceMasked: 'api.example.com',
      },
      t,
      'masked'
    );
    expect(redundantHostDisplay.primary).toBe('api.example.com');
    expect(redundantHostDisplay.meta).toBe('');
  });

  it('demotes opaque h:<64hex> out of primary and ordinary meta when a better candidate exists', () => {
    const validHash = '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef';
    const display = buildRealtimeSourceDisplay(
      {
        source: `h:${validHash}`,
        sourceMasked: `h:${validHash}`,
        channelHost: 'api.example.com',
        channel: '',
        provider: '',
        account: 'alice@example.com',
        accountMasked: 'ali***@example.com',
        authLabel: '',
      },
      t,
      'masked'
    );

    expect(display.primary).toBe('api.example.com');
    expect(display.meta).toBe('ali***@example.com');
    expect(display.meta).not.toContain(validHash);
  });

  it('never leaks raw opaque row.source in masked mode when masked projections are missing, while exposing it in full mode', () => {
    const validHash = '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef';
    const unprojectedRow = {
      source: `h:${validHash}`,
      sourceMasked: '-',
      account: 'private@example.com',
      accountMasked: '-',
      authLabel: 'private@example.com',
      channel: '',
      channelHost: 'api.example.com',
      provider: 'codex',
    };

    const maskedWithContext = buildRealtimeSourceDisplay(unprojectedRow, t, 'masked');
    expect(maskedWithContext.primary).toBe('api.example.com');
    expect(maskedWithContext.meta).toBe('Provider: codex');
    expect(JSON.stringify(maskedWithContext)).not.toContain(`h:${validHash}`);
    expect(JSON.stringify(maskedWithContext)).not.toContain('private@example.com');

    const fullWithContext = buildRealtimeSourceDisplay(unprojectedRow, t, 'full');
    expect(fullWithContext.primary).toBe('api.example.com');
    expect(fullWithContext.meta).toBe('Provider: codex');
    expect(fullWithContext.title).toContain(`h:${validHash}`);
    expect(fullWithContext.title).toContain('private@example.com');

    const bareOpaqueUnprojectedRow = {
      source: `h:${validHash}`,
      sourceMasked: '-',
      account: '',
      accountMasked: '-',
      authLabel: '',
      channel: '',
      channelHost: '',
      provider: '',
    };

    const maskedBare = buildRealtimeSourceDisplay(bareOpaqueUnprojectedRow, t, 'masked');
    expect(maskedBare.primary).toBe('-');
    expect(maskedBare.meta).toBe('');
    expect(JSON.stringify(maskedBare)).not.toContain(`h:${validHash}`);

    const fullBare = buildRealtimeSourceDisplay(bareOpaqueUnprojectedRow, t, 'full');
    expect(fullBare.primary).toBe(`h:${validHash}`);
    expect(fullBare.title).toContain(`h:${validHash}`);
  });
});

describe('buildRealtimeSourceDisplay OAuth plugin providers', () => {
  it('prefers the account identity over a plugin provider name when channel equals provider', () => {
    const pluginRow = {
      account: 'alice@workbuddy.cn',
      accountMasked: 'ali***@workbuddy.cn',
      authLabel: 'workbuddy-cn-alice.json',
      channel: 'workbuddy-cn',
      channelHost: '-',
      provider: 'workbuddy-cn',
      source: 'alice@workbuddy.cn',
      sourceMasked: 'ali***@workbuddy.cn',
    };

    const masked = buildRealtimeSourceDisplay(pluginRow, t, 'masked');
    expect(masked.primary).toBe('ali***@workbuddy.cn');
    expect(masked.meta).toBe('Provider: workbuddy-cn');

    const full = buildRealtimeSourceDisplay(pluginRow, t, 'full');
    expect(full.primary).toBe('alice@workbuddy.cn');
    expect(full.meta).toBe('Provider: workbuddy-cn');
  });
});
