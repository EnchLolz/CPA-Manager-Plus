import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { FreshSetupWizard } from './FreshSetupWizard';
import { BOOTSTRAP_UI, createBootstrapTransport, type FreshOperation } from './bootstrapTransport';
import { setFullWebLanguage } from '../i18n/fullweb';
import { bootstrapJourneyText as j } from '../i18n/bootstrapJourney';

const identity = {
  admissionId: 'admission',
  installationId: 'installation',
  generation: 'generation',
  databasePath: '/home/alice/cpamp/data/usage.sqlite',
  operationId: 'operation',
};

let renderer: ReactTestRenderer;

beforeEach(() => {
  setFullWebLanguage('zh-CN');
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('window', { location: new URL('http://127.0.0.1:18317' + BOOTSTRAP_UI) });
  vi.stubGlobal('localStorage', { setItem: vi.fn() });
  vi.stubGlobal('sessionStorage', { setItem: vi.fn() });
});

afterEach(async () => {
  if (renderer) await act(async () => renderer.unmount());
  vi.unstubAllGlobals();
});

function hasTestId(id: string): boolean {
  return renderer.root.findAllByProps({ 'data-testid': id }).length > 0;
}

describe('FreshSetupWizard linux-user-external deployment profile', () => {
  it('hides managed and adopt options, defaults to connect_external, and renders localized notice', async () => {
    const op: FreshOperation = {
      identity,
      revision: 1,
      adminInitialized: false,
      gatewayPending: false,
      routing: {
        stage: 'unprepared',
        revision: 0,
        target: '',
        committed: false,
      },
      deploymentProfile: 'linux-user-external',
      allowedStrategies: ['connect_external'],
    };
    const transport = createBootstrapTransport(vi.fn() as unknown as typeof fetch);

    await act(async () => {
      renderer = create(<FreshSetupWizard transport={transport} initialOperation={op} />);
    });

    expect(hasTestId('choose-connect_external')).toBe(true);
    expect(hasTestId('choose-new_managed')).toBe(false);
    expect(hasTestId('choose-adopt_existing')).toBe(false);
    expect(hasTestId('user-external-mode-notice')).toBe(true);

    const extBtn = renderer.root.findByProps({ 'data-testid': 'choose-connect_external' });
    expect(extBtn.props['aria-pressed']).toBe(true);

    const notice = renderer.root.findByProps({ 'data-testid': 'user-external-mode-notice' });
    expect(notice.children.join('')).toContain(j('userExternalModeNotice', 'zh-CN'));
  });

  it('preserves all three strategies when deploymentProfile is omitted (standard deployments)', async () => {
    const op: FreshOperation = {
      identity,
      revision: 1,
      adminInitialized: false,
      gatewayPending: false,
      routing: {
        stage: 'unprepared',
        revision: 0,
        target: '',
        committed: false,
      },
    };
    const transport = createBootstrapTransport(vi.fn() as unknown as typeof fetch);

    await act(async () => {
      renderer = create(<FreshSetupWizard transport={transport} initialOperation={op} />);
    });

    expect(hasTestId('choose-new_managed')).toBe(true);
    expect(hasTestId('choose-adopt_existing')).toBe(true);
    expect(hasTestId('choose-connect_external')).toBe(true);
    expect(hasTestId('user-external-mode-notice')).toBe(false);

    const managedBtn = renderer.root.findByProps({ 'data-testid': 'choose-new_managed' });
    expect(managedBtn.props['aria-pressed']).toBe(true);
  });
});
