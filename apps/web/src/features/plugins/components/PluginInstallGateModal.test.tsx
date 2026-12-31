const memoryStorage = new Map<string, string>();
Object.defineProperty(globalThis, 'localStorage', {
  configurable: true,
  value: {
    getItem: (key: string) => memoryStorage.get(key) ?? null,
    setItem: (key: string, value: string) => {
      memoryStorage.set(key, String(value));
    },
    removeItem: (key: string) => {
      memoryStorage.delete(key);
    },
  },
});
if (typeof globalThis.window === 'undefined') {
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    value: globalThis,
  });
}

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT =
  true;

import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import type { PluginStoreEntry } from '@/types';
import { Button } from '@/components/ui/Button';
import { PluginInstallGateModal } from './PluginInstallGateModal';

const mocks = vi.hoisted(() => ({
  authState: {
    apiBase: 'https://cpa.test',
    managementKey: 'secret',
    connectionStatus: 'connected',
    supportsPlugin: true,
  },
}));

vi.mock('@/stores', () => ({
  useAuthStore: (selector?: (state: typeof mocks.authState) => unknown) =>
    selector ? selector(mocks.authState) : mocks.authState,
}));

vi.mock('@/components/ui/Modal', () => ({
  Modal: ({
    open,
    title,
    children,
    footer,
  }: {
    open: boolean;
    title?: React.ReactNode;
    children?: React.ReactNode;
    footer?: React.ReactNode;
  }) =>
    open ? (
      <div data-testid="modal">
        <div data-testid="modal-title">{title}</div>
        <div>{children}</div>
        <div data-testid="modal-footer">{footer}</div>
      </div>
    ) : null,
}));

const baseEntry: PluginStoreEntry = {
  storeId: 'official:demo',
  sourceId: 'official',
  sourceName: 'official',
  sourceUrl: '',
  id: 'demo',
  name: 'Demo &amp; Plugin',
  description: '',
  author: 'tester',
  version: '1.0.0',
  repository: 'https://github.com/router-for-me/demo',
  installType: 'local',
  authRequired: false,
  authConfigured: false,
  platforms: [],
  logo: '',
  homepage: '',
  license: '',
  tags: [],
  installed: false,
  installedVersion: '',
  path: '',
  configured: false,
  registered: false,
  enabled: false,
  effectiveEnabled: false,
  updateAvailable: false,
};

async function flushPromises() {
  await Promise.resolve();
  await Promise.resolve();
}

const extractText = (node: unknown): string => {
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(extractText).join('');
  if (node && typeof node === 'object' && 'children' in node) {
    return extractText(node.children);
  }
  return '';
};

describe('PluginInstallGateModal', () => {
  let renderer: ReactTestRenderer | undefined;

  beforeEach(async () => {
    await i18n.changeLanguage('en');
    Object.defineProperty(globalThis, 'window', {
      configurable: true,
      value: {
        location: { origin: 'https://cpa.test' },
      },
    });
  });

  afterEach(async () => {
    vi.restoreAllMocks();
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
      renderer = undefined;
    }
  });

  it('decodes the plugin name and renders the repository link', async () => {
    await act(async () => {
      renderer = create(
        <PluginInstallGateModal
          open
          entry={baseEntry}
          isUpdate={false}
          installing={false}
          onClose={vi.fn()}
          onConfirm={vi.fn()}
        />
      );
      await flushPromises();
    });

    const tree = JSON.stringify(renderer!.toJSON());
    expect(tree).toContain('Demo & Plugin');
    expect(tree).toContain('router-for-me/demo');
  });

  it('only renders a logo owned by this entry and rejects another plugin resource path (H4)', async () => {
    await act(async () => {
      renderer = create(
        <PluginInstallGateModal
          open
          entry={{
            ...baseEntry,
            id: 'store-entry',
            logo: '/v0/resource/plugins/other-installed-plugin/logo.svg',
          }}
          isUpdate={false}
          installing={false}
          onClose={vi.fn()}
          onConfirm={vi.fn()}
        />
      );
      await flushPromises();
    });

    expect(JSON.stringify(renderer!.toJSON())).not.toContain('other-installed-plugin');
  });

  it('renders an owned same-origin logo for the entry itself', async () => {
    await act(async () => {
      renderer = create(
        <PluginInstallGateModal
          open
          entry={{
            ...baseEntry,
            id: 'store-entry',
            logo: '/v0/resource/plugins/store-entry/logo.svg',
          }}
          isUpdate={false}
          installing={false}
          onClose={vi.fn()}
          onConfirm={vi.fn()}
        />
      );
      await flushPromises();
    });

    expect(JSON.stringify(renderer!.toJSON())).toContain(
      'https://cpa.test/v0/resource/plugins/store-entry/logo.svg'
    );
  });

  it('prefers the resolved logoUrl prop over entry.logo', async () => {
    await act(async () => {
      renderer = create(
        <PluginInstallGateModal
          open
          entry={baseEntry}
          isUpdate={false}
          installing={false}
          logoUrl="data:image/svg+xml;base64,PHN2Zy8+"
          onClose={vi.fn()}
          onConfirm={vi.fn()}
        />
      );
      await flushPromises();
    });

    expect(JSON.stringify(renderer!.toJSON())).toContain('data:image/svg+xml;base64,PHN2Zy8+');
  });

  it('handles rejected onConfirm cleanly without unhandled rejections', async () => {
    const onConfirm = vi.fn(async () => {
      throw new Error('install rejected');
    });
    await act(async () => {
      renderer = create(
        <PluginInstallGateModal
          open
          entry={baseEntry}
          isUpdate={false}
          installing={false}
          onClose={vi.fn()}
          onConfirm={onConfirm}
        />
      );
      await flushPromises();
    });

    const step1Btn = renderer!.root
      .findAllByType('button')
      .find((node) => extractText(node).includes('I want to install this plugin'))!;
    await act(async () => {
      step1Btn.props.onClick();
      await flushPromises();
    });

    const step2Btn = renderer!.root
      .findAllByType('button')
      .find((node) => extractText(node).includes('I have read and understand these risks'))!;
    await act(async () => {
      step2Btn.props.onClick();
      await flushPromises();
    });

    const idInput = renderer!.root.findByType('input');
    await act(async () => {
      idInput.props.onChange({ target: { value: 'demo' } });
      await flushPromises();
    });

    const confirmBtn = renderer!.root
      .findAllByType('button')
      .find((node) => extractText(node).includes('Install this plugin'))!;
    await act(async () => {
      await expect(Promise.resolve(confirmBtn.props.onClick())).resolves.toBeUndefined();
      await flushPromises();
    });
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  it('preserves direct subproject path in confirm token and resets confirmation when target changes', async () => {
    const onConfirm = vi.fn();
    const directSubprojectEntry: PluginStoreEntry = {
      ...baseEntry,
      storeId: 'community/subproject',
      sourceId: 'community',
      sourceName: 'Community',
      sourceUrl: 'https://community.example/registry.json',
      id: 'subproject',
      name: 'Subproject Plugin',
      repository:
        'https://github.com/xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/cpa-manager-plus',
      installType: 'direct',
    };

    act(() => {
      renderer = create(
        <PluginInstallGateModal
          open
          entry={directSubprojectEntry}
          isUpdate={false}
          mode="reinstall"
          targetVersion="v1.0.0"
          installing={false}
          onClose={vi.fn()}
          onConfirm={onConfirm}
        />
      );
    });

    const step1Text = JSON.stringify(renderer!.toJSON());
    expect(step1Text).toContain(
      'xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/cpa-manager-plus'
    );

    // Advance to step 2 (origin grid shows repository subpath, source, and pinned target version).
    act(() => {
      renderer!.root.findByType(Button).props.onClick();
    });
    const step2Text = JSON.stringify(renderer!.toJSON());
    expect(step2Text).toContain('v1.0.0');
    expect(step2Text).toContain(
      'xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/cpa-manager-plus'
    );

    // Advance to step 3.
    act(() => {
      renderer!.root.findByType(Button).props.onClick();
    });

    const input = renderer!.root.findByType('input');
    // Root owner/repo alone must NOT unlock confirmation for a direct subproject!
    act(() => {
      input.props.onChange({ target: { value: 'xinghaix/CLIProxyAPI-Plugins-Store' } });
    });
    expect(renderer!.root.findByType(Button).props.disabled).toBe(true);

    // Full subproject path unlocks confirmation.
    act(() => {
      input.props.onChange({
        target: { value: 'xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/cpa-manager-plus' },
      });
    });
    expect(renderer!.root.findByType(Button).props.disabled).toBe(false);

    // Changing target version invalidates previous typed confirmation and resets to step 1.
    act(() => {
      renderer!.update(
        <PluginInstallGateModal
          open
          entry={directSubprojectEntry}
          isUpdate={false}
          mode="reinstall"
          targetVersion="v1.1.0"
          installing={false}
          onClose={vi.fn()}
          onConfirm={onConfirm}
        />
      );
    });
    expect(renderer!.root.findAllByType('input')).toHaveLength(0);
  });
});
