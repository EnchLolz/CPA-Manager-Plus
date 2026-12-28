import type { ButtonHTMLAttributes, ReactNode } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { OAuthFlowDialog } from './OAuthFlowDialog';

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

vi.mock('react-i18next', () => ({
  initReactI18next: { type: '3rdParty', init: () => undefined },
  useTranslation: () => ({ t: (key: string) => key }),
}));

vi.mock('@/components/ui/Modal', () => ({
  Modal: ({ open, children }: { open: boolean; children?: ReactNode }) =>
    open ? <div>{children}</div> : null,
}));

vi.mock('@/components/ui/Button', () => ({
  Button: ({ children, ...props }: ButtonHTMLAttributes<HTMLButtonElement>) => (
    <button {...props}>{children}</button>
  ),
}));

vi.mock('@/components/ui/Input', () => ({
  Input: () => null,
}));

vi.mock('@/components/ui/LoadingSpinner', () => ({
  LoadingSpinner: () => null,
}));

vi.mock('@/components/ui/icons', () => ({
  IconCheck: () => null,
  IconCopy: () => null,
  IconExternalLink: () => null,
  IconInfo: () => null,
  IconKey: () => null,
  IconRefreshCw: () => null,
}));

vi.mock('@/utils/clipboard', () => ({
  copyToClipboard: vi.fn(async () => true),
}));

vi.mock('../providers', () => ({
  resolveThemedIcon: () => null,
}));

const textContent = (node: unknown): string => {
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(textContent).join('');
  if (node && typeof node === 'object' && 'children' in node) {
    return textContent(node.children);
  }
  return '';
};

describe('OAuthFlowDialog authorization URL scheme guard', () => {
  let renderer: ReactTestRenderer | null = null;

  afterEach(() => {
    if (renderer) {
      act(() => renderer?.unmount());
      renderer = null;
    }
    vi.unstubAllGlobals();
  });

  const renderDialog = async (url: string) => {
    await act(async () => {
      renderer = create(
        <OAuthFlowDialog
          card={{
            id: 'codex',
            labelKey: 'auth_login.codex_oauth_title',
            flow: 'callback',
            supportsCallback: true,
            icon: { light: '', dark: '' },
          } as never}
          state={{
            url,
            state: 'state-1',
            polling: true,
            status: 'waiting',
            callback: '',
            callbackStatus: 'idle',
            callbackSubmitting: false,
            error: '',
          } as never}
          theme="light"
          connected
          isReauthTarget={false}
          providerText={(p, s) => `${p}.${s}`}
          onStart={vi.fn()}
          onCancel={vi.fn()}
          onResumePolling={vi.fn()}
          onCallbackChange={vi.fn()}
          onSubmitCallback={vi.fn()}
          onNavigateAccounts={vi.fn()}
          onClose={vi.fn()}
        />
      );
    });
    return renderer!.root
      .findAllByType('button')
      .find((btn) => textContent(btn).includes('auth_login.oauth_open_link'));
  };

  it('opens valid https authorization URLs with query strings and fragments', async () => {
    const openSpy = vi.fn();
    vi.stubGlobal('window', {
      open: openSpy,
      setTimeout: globalThis.setTimeout,
      clearTimeout: globalThis.clearTimeout,
    });
    const url = 'https://auth.example/authorize?client_id=1&scope=openid#frag';

    const openBtn = await renderDialog(url);
    expect(openBtn).toBeDefined();
    expect(openBtn!.props.disabled).toBe(false);
    act(() => {
      openBtn!.props.onClick();
    });
    expect(openSpy).toHaveBeenCalledWith(url, '_blank', 'noopener,noreferrer');
  });

  it('disables and skips window.open for javascript, data, file, and custom schemes', async () => {
    const openSpy = vi.fn();
    vi.stubGlobal('window', {
      open: openSpy,
      setTimeout: globalThis.setTimeout,
      clearTimeout: globalThis.clearTimeout,
    });

    for (const url of [
      'javascript:alert(1)',
      'data:text/html,<script>alert(1)</script>',
      'file:///etc/passwd',
      'custom://oauth/start',
    ]) {
      const openBtn = await renderDialog(url);
      expect(openBtn, url).toBeDefined();
      expect(openBtn!.props.disabled, url).toBe(true);
      act(() => {
        openBtn!.props.onClick();
      });
    }
    expect(openSpy).not.toHaveBeenCalled();
  });
});
