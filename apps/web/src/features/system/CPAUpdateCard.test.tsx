import type { ReactNode } from 'react';
import { act, create, type ReactTestInstance, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, describe, expect, it, vi } from 'vitest';
import en from '@/i18n/locales/en.json';
import { CPA_UPDATE_MAX_UPLOAD_BYTES } from './cpaUpdateApi';
import zhCN from '@/i18n/locales/zh-CN.json';
import zhTW from '@/i18n/locales/zh-TW.json';
import ru from '@/i18n/locales/ru.json';
import { CPAUpdateCard } from './CPAUpdateCard';
import { formatDateTime } from '@/utils/format';
import type { CPAUpdateFlow } from './useCPAUpdateFlow';
import type { CPAUpdateState } from './cpaUpdateApi';
import { originalArtifact, updateIntent, updateStatus } from './cpaUpdateTestFixtures';

const copyMock = vi.hoisted(() => vi.fn<(...args: unknown[]) => Promise<boolean>>());
vi.mock('@/utils/clipboard', () => ({ copyToClipboard: (...args: unknown[]) => copyMock(...args) }));
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, options?: Record<string, unknown>) => {
      const value = key
        .split('.')
        .reduce<unknown>(
          (source, part) =>
            source && typeof source === 'object'
              ? (source as Record<string, unknown>)[part]
              : undefined,
          en
        );
      let result = typeof value === 'string' ? value : String(options?.defaultValue ?? key);
      for (const [name, replacement] of Object.entries(options ?? {})) {
        result = result.split('{{' + name + '}}').join(String(replacement));
      }
      return result;
    },
    i18n: { language: 'en' },
  }),
}));
vi.mock('@/components/ui/Modal', () => ({
  Modal: ({
    open,
    title,
    children,
    footer,
  }: {
    open: boolean;
    title: ReactNode;
    children: ReactNode;
    footer: ReactNode;
  }) =>
    open ? (
      <div role="dialog">
        <h2>{title}</h2>
        {children}
        {footer}
      </div>
    ) : null,
}));
vi.mock('@/components/ui/Drawer', () => ({
  Drawer: ({
    open,
    title,
    children,
    onClose,
  }: {
    open: boolean;
    title: ReactNode;
    children: ReactNode;
    onClose: () => void;
  }) =>
    open ? (
      <aside data-testid="cpa-release-drawer">
        <button type="button" data-testid="cpa-release-drawer-close" onClick={onClose}>
          Close
        </button>
        {title}
        {children}
      </aside>
    ) : null,
}));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let renderer: ReactTestRenderer | undefined;
const text = (node: ReactTestInstance): string =>
  node.children.map((child) => (typeof child === 'string' ? child : text(child))).join('');
const button = (label: string) =>
  renderer!.root.find((node) => node.type === 'button' && text(node) === label);
const flowState = (patch: Partial<CPAUpdateFlow> = {}): CPAUpdateFlow => ({
  status: updateStatus(),
  statusError: false,
  intent: null,
  recoveryRecord: { raw: JSON.stringify(updateIntent()) },
  stage: 'idle',
  recoveredSession: false,
  prepareProgress: null,
  initialized: true,
  busy: false,
  storageError: null,
  available: true,
  scope: 'scope-a',
  unresolved: false,
  canCheck: true,
  canPrepare: true,
  canActivate: false,
  canRetry: false,
  refresh: vi.fn(),
  check: vi.fn(),
  prepare: vi.fn(),
  prepareUpload: vi.fn(),
  activate: vi.fn(),
  retry: vi.fn(),
  forget: vi.fn(),
  adoptBaseline: vi.fn(),
  ...patch,
});
const render = async (flow: CPAUpdateFlow) => {
  await act(async () => {
    if (renderer) renderer.update(<CPAUpdateCard flow={flow} />);
    else renderer = create(<CPAUpdateCard flow={flow} />);
  });
};
const click = async (label: string) => {
  await act(async () => {
    button(label).props.onClick();
  });
};
afterEach(async () => {
  copyMock.mockReset();
  copyMock.mockResolvedValue(true);
  if (renderer)
    await act(async () => {
      renderer?.unmount();
    });
  renderer = undefined;
});

describe('CPA update product controls', () => {
  it('keeps the CPA card compact with only the drawer trigger and strips release-asset boilerplate inside the drawer', async () => {
    await render(
      flowState({
        status: updateStatus({
          release_notes: [
            '<!-- cliproxyapi-linux-release-assets:start -->',
            '## Linux release assets',
            '- `CLIProxyAPI_<version>_linux_<arch>.tar.gz` is the default Linux build.',
            '<!-- cliproxyapi-linux-release-assets:end -->',
            '',
            "## What's Changed",
            '* fix: preserve stream retry',
            '* feat: lower memory usage',
            '* perf: faster boot',
            '* chore: extra fourth item',
          ].join('\n'),
          release_url: 'https://github.com/router-for-me/CLIProxyAPI/releases/tag/v7.2.0',
          published_at: '2026-12-25T18:30:00Z',
        }),
      })
    );
    const links = renderer!.root.findAllByType('a');
    expect(links.map((link) => link.props.href)).toEqual([
      'https://github.com/router-for-me/CLIProxyAPI/releases/tag/v7.1.0',
    ]);
    expect(text(links[0])).toBe('7.1.0');

    // Main CPA card does not dump inline release notes or asset boilerplate; only the drawer button is shown.
    const pageText = text(renderer!.root);
    expect(pageText).not.toContain('CLIProxyAPI_<version>_linux_<arch>.tar.gz');
    expect(pageText).not.toContain('fix: preserve stream retry');
    expect(pageText).toContain(en.manager_updates.open_release_drawer);

    const openDrawerBtn = renderer!.root.find(
      (node) => node.type === 'button' && text(node) === en.manager_updates.open_release_drawer
    );
    await act(async () => {
      openDrawerBtn.props.onClick();
    });
    const drawer = renderer!.root.findByProps({ 'data-testid': 'cpa-release-drawer' });
    const drawerText = text(drawer);
    expect(drawerText).toContain(en.cpa_updates.release_drawer_title);
    expect(drawerText).not.toContain('cliproxyapi-linux-release-assets');
    expect(drawerText).not.toContain('CLIProxyAPI_<version>_linux_<arch>.tar.gz');
    expect(drawerText).toContain('fix: preserve stream retry');
    expect(drawerText).toContain('chore: extra fourth item');
    expect(drawerText).toContain(
      en.cpa_updates.published_at.replace(
        '{{time}}',
        formatDateTime(new Date('2026-12-25T18:30:00Z'), 'en')
      )
    );
    const fullLink = drawer.findByType('a');
    expect(fullLink.props.href).toBe('https://github.com/router-for-me/CLIProxyAPI/releases/tag/v7.2.0');
    expect(fullLink.props.target).toBe('_blank');
  });

  it('shows the empty release-notes notice in the drawer when upstream notes contain only asset boilerplate', async () => {
    await render(
      flowState({
        status: updateStatus({
          release_notes: [
            '<!-- cliproxyapi-linux-release-assets:start -->',
            '## Linux release assets',
            '- `CLIProxyAPI_<version>_linux_<arch>.tar.gz` is the default Linux build.',
            '<!-- cliproxyapi-linux-release-assets:end -->',
          ].join('\n'),
          release_url: 'https://github.com/router-for-me/CLIProxyAPI/releases/tag/v7.2.0',
        }),
      })
    );
    const openDrawerBtn = renderer!.root.find(
      (node) => node.type === 'button' && text(node) === en.manager_updates.open_release_drawer
    );
    await act(async () => {
      openDrawerBtn.props.onClick();
    });
    const drawer = renderer!.root.findByProps({ 'data-testid': 'cpa-release-drawer' });
    const drawerText = text(drawer);
    expect(drawerText).toContain(en.cpa_updates.release_notes_empty);
    expect(drawerText).not.toContain('Linux release assets');
    expect(drawer.findByType('a').props.href).toBe(
      'https://github.com/router-for-me/CLIProxyAPI/releases/tag/v7.2.0'
    );
  });

  it('opens the release drawer with an empty notice when inline release notes are absent, and falls back to the release list for unrecognized targets', async () => {
    await render(flowState());
    const openDrawerBtn = renderer!.root.find(
      (node) => node.type === 'button' && text(node) === en.manager_updates.open_release_drawer
    );
    await act(async () => {
      openDrawerBtn.props.onClick();
    });
    const drawer = renderer!.root.findByProps({ 'data-testid': 'cpa-release-drawer' });
    expect(text(drawer)).toContain(en.cpa_updates.release_notes_empty);
    expect(drawer.findByType('a').props.href).toBe(
      'https://github.com/router-for-me/CLIProxyAPI/releases/tag/v7.2.0'
    );

    await render(flowState({ status: updateStatus({ target_version: 'custom-build' }) }));
    const fallback = renderer!.root.find(
      (node) => node.type === 'a' && text(node) === en.cpa_updates.official_releases
    );
    expect(fallback.props.href).toBe('https://github.com/router-for-me/CLIProxyAPI/releases');
    await render(
      flowState({
        status: updateStatus({
          release_url: 'javascript:alert(1)',
        }),
      })
    );
    expect(
      renderer!.root.findAll((node) => node.type === 'a' && node.props.href === 'javascript:alert(1)')
    ).toHaveLength(0);
  });

  it('hides discovery metadata for version B when the prepared intent targets version A', async () => {
    await render(
      flowState({
        stage: 'prepared',
        unresolved: true,
        canPrepare: false,
        canActivate: true,
        intent: updateIntent({ target_version: '7.2.0' }),
        status: updateStatus({
          target_version: '7.3.0',
          release_notes: '## 7.3.0 Notes\n* feat: version B only change',
          release_url: 'https://github.com/router-for-me/CLIProxyAPI/releases/tag/v7.3.0',
          published_at: '2026-12-26T06:00:00Z',
        }),
      })
    );
    const pageText = text(renderer!.root);
    expect(pageText).not.toContain('version B only change');

    const openDrawerBtn = renderer!.root.find(
      (node) => node.type === 'button' && text(node) === en.manager_updates.open_release_drawer
    );
    await act(async () => {
      openDrawerBtn.props.onClick();
    });
    const drawer = renderer!.root.findByProps({ 'data-testid': 'cpa-release-drawer' });
    const drawerText = text(drawer);
    expect(drawerText).toContain('7.2.0');
    expect(drawerText).toContain(en.cpa_updates.release_notes_empty);
    expect(drawerText).not.toContain('version B only change');
    expect(drawerText).not.toContain(
      en.cpa_updates.published_at.replace(
        '{{time}}',
        formatDateTime(new Date('2026-12-26T06:00:00Z'), 'en')
      )
    );
    const links = drawer.findAllByType('a');
    expect(links.map((link) => link.props.href)).toEqual([
      'https://github.com/router-for-me/CLIProxyAPI/releases/tag/v7.2.0',
    ]);
  });

  it('offers only the installed release link for an external CPA despite retained discovery notes', async () => {
    await render(
      flowState({
        status: updateStatus({
          mode: 'external',
          state: 'managed_externally',
          release_notes: '* hidden note',
        }),
      })
    );
    const links = renderer!.root.findAllByType('a');
    expect(links.map((link) => link.props.href)).toEqual([
      'https://github.com/router-for-me/CLIProxyAPI/releases/tag/v7.1.0',
    ]);
    expect(text(renderer!.root)).not.toContain('hidden note');
    expect(text(renderer!.root)).not.toContain(en.cpa_updates.update_now_action);
  });

  it('labels the retained candidate as a previous result after a transport failure while keeping release notes accessible', async () => {
    await render(
      flowState({
        statusError: true,
        canPrepare: false,
        status: updateStatus({ release_notes: '* fix: retained note' }),
      })
    );
    expect(text(renderer!.root)).toContain(en.manager_updates.cached_check_result);
    expect(text(renderer!.root)).not.toContain('fix: retained note');
    const openDrawerBtn = renderer!.root.find(
      (node) => node.type === 'button' && text(node) === en.manager_updates.open_release_drawer
    );
    await act(async () => {
      openDrawerBtn.props.onClick();
    });
    const drawer = renderer!.root.findByProps({ 'data-testid': 'cpa-release-drawer' });
    expect(text(drawer)).toContain('fix: retained note');
    expect(drawer.findByType('a').props.href).toBe(
      'https://github.com/router-for-me/CLIProxyAPI/releases/tag/v7.2.0'
    );
  });
  it.each([
    'never_checked',
    'up_to_date',
    'update_available',
    'ahead_of_stable',
    'unknown_version',
    'unsupported',
    'managed_externally',
  ] satisfies CPAUpdateState[])(
    'presents %s independently without exposing artifact identity',
    async (state) => {
      await render(flowState({ status: updateStatus({ state }) }));
      const content = text(renderer!.root);
      expect(content).toContain(en.cpa_updates[state]);
      expect(content).toContain('CPA Engine');
      expect(content).toContain('7.1.0');
      expect(content).not.toContain(originalArtifact);
      expect(renderer!.root.findAllByProps({ 'aria-live': 'polite' }).length).toBeGreaterThan(0);
    }
  );

  it('shows External management without check, prepare, activate, or retry actions', async () => {
    await render(
      flowState({
        status: updateStatus({ mode: 'external', state: 'managed_externally' }),
        intent: updateIntent({ phase: 'activate' }),
        stage: 'not_found',
        unresolved: true,
        canRetry: true,
      })
    );
    const labels = renderer!.root.findAllByType('button').map(text);
    expect(text(renderer!.root)).toContain(en.cpa_updates.managed_externally);
    expect(labels).not.toContain(en.cpa_updates.check);
    expect(labels).not.toContain(en.cpa_updates.prepare_action);
    expect(labels).not.toContain(en.cpa_updates.activate_action);
    expect(labels).not.toContain(en.cpa_updates.retry_same);
  });

  it('requires activation confirmation and supports cancel before submitting', async () => {
    const intent = updateIntent({ client_stage: 'prepared' });
    const flow = flowState({
      intent,
      stage: 'prepared',
      unresolved: true,
      canCheck: false,
      canPrepare: false,
      canActivate: true,
    });
    await render(flow);
    expect(button(en.cpa_updates.check).props.disabled).toBe(true);
    await click(en.cpa_updates.activate_action);
    expect(flow.activate).not.toHaveBeenCalled();
    expect(text(renderer!.root.findByProps({ role: 'dialog' }))).toContain(
      'existing requests may be briefly interrupted'
    );
    await click(en.common.cancel);
    expect(renderer!.root.findAllByProps({ role: 'dialog' })).toHaveLength(0);
    expect(flow.activate).not.toHaveBeenCalled();
    await click(en.cpa_updates.activate_action);
    await click(en.cpa_updates.activate_confirm);
    expect(flow.activate).toHaveBeenCalledExactlyOnceWith(intent);
  });

  it('confirms that forgetting does not cancel Runtime and may lose uncertain correlation', async () => {
    const flow = flowState({
      intent: updateIntent(),
      stage: 'outcome_unknown',
      unresolved: true,
      canPrepare: false,
      canCheck: false,
    });
    await render(flow);
    await click(en.cpa_updates.forget);
    expect(flow.forget).not.toHaveBeenCalled();
    const dialog = text(renderer!.root.findByProps({ role: 'dialog' }));
    expect(dialog).toContain('does not cancel');
    expect(dialog).toContain('lose the link to this uncertain operation');
    await click(en.cpa_updates.forget_confirm);
    expect(flow.forget).toHaveBeenCalledExactlyOnceWith(flow.recoveryRecord);
  });

  it.each(['prepared', 'corrupt'] as const)(
    'binds Forget to the original %s record across same-scope changes',
    async (kind) => {
      const original = {
        raw:
          kind === 'corrupt'
            ? 'invalid record'
            : JSON.stringify(updateIntent({ client_stage: 'prepared' })),
      };
      const flow = flowState({
        intent: kind === 'corrupt' ? null : updateIntent({ client_stage: 'prepared' }),
        recoveryRecord: original,
        unresolved: true,
      });
      await render(flow);
      await click(en.cpa_updates.forget);
      await render({
        ...flow,
        intent: updateIntent({ phase: 'activate' }),
        recoveryRecord: { raw: JSON.stringify(updateIntent({ phase: 'activate' })) },
      });
      await click(en.cpa_updates.forget_confirm);
      expect(flow.forget).toHaveBeenCalledExactlyOnceWith(original);
    }
  );

  it.each(['prepare', 'activate'] as const)(
    'offers explicit same-request replay for missing %s with activation confirmation when needed',
    async (phase) => {
      const intent = updateIntent({ phase, source_mode: 'github' });
      const flow = flowState({
        intent,
        stage: 'not_found',
        unresolved: true,
        canCheck: false,
        canPrepare: false,
        canRetry: true,
      });
      await render(flow);
      expect(text(renderer!.root)).toContain(en.cpa_updates.flow.not_found);
      expect(flow.retry).not.toHaveBeenCalled();
      await click(en.cpa_updates.retry_same);
      if (phase === 'activate') {
        expect(flow.retry).not.toHaveBeenCalled();
        expect(renderer!.root.findByProps({ role: 'dialog' })).toBeDefined();
        await click(en.cpa_updates.activate_confirm);
      }
      expect(flow.retry).toHaveBeenCalledExactlyOnceWith(intent);
    }
  );

  it('withholds activation for an uncertain prepare even when the current version matches', async () => {
    const intent = updateIntent();
    await render(
      flowState({
        intent,
        stage: 'outcome_unknown',
        unresolved: true,
        canPrepare: false,
        canCheck: false,
        status: updateStatus({ state: 'up_to_date', current_version: intent.target_version }),
      })
    );
    expect(text(renderer!.root)).toContain(en.cpa_updates.flow.outcome_unknown);
    expect(renderer!.root.findAllByType('button').map(text)).not.toContain(
      en.cpa_updates.activate_action
    );
    expect(text(renderer!.root)).not.toContain(en.cpa_updates.flow.already_applied);
  });

  it('presents already_applied as a distinct terminal result', async () => {
    await render(
      flowState({
        intent: updateIntent({ phase: 'activate' }),
        stage: 'already_applied',
        status: updateStatus({ state: 'up_to_date' }),
        canPrepare: false,
      })
    );
    expect(text(renderer!.root)).toContain(en.cpa_updates.flow.already_applied);
    expect(text(renderer!.root)).not.toContain(en.cpa_updates.flow.succeeded);
  });

  it('closes stale confirmation after auth/service scope changes', async () => {
    const flow = flowState({
      intent: updateIntent({ client_stage: 'prepared' }),
      stage: 'prepared',
      canActivate: true,
      unresolved: true,
    });
    await render(flow);
    await click(en.cpa_updates.activate_action);
    await render(flowState({ scope: 'scope-b' }));
    expect(renderer!.root.findAllByProps({ role: 'dialog' })).toHaveLength(0);
    expect(flow.activate).not.toHaveBeenCalled();
  });

  it('announces blocked storage without displaying backend error messages', async () => {
    await render(
      flowState({
        storageError: 'corrupt',
        canPrepare: false,
        canCheck: false,
        status: updateStatus({ last_error: 'private runtime path and token' }),
      })
    );
    expect(text(renderer!.root.findByProps({ role: 'alert' }))).toBe(
      en.cpa_updates.storage_corrupt
    );
    expect(text(renderer!.root)).not.toContain('private runtime path and token');
  });

  it('has complete, nonempty matching translation keys in all four locales', () => {
    const flatten = (source: Record<string, unknown>, prefix = ''): Record<string, string> =>
      Object.fromEntries(
        Object.entries(source).flatMap(([key, value]) =>
          typeof value === 'string'
            ? [[prefix + key, value]]
            : Object.entries(flatten(value as Record<string, unknown>, prefix + key + '.'))
        )
      );
    const reference = flatten(en.cpa_updates);
    const managerRef = flatten(en.manager_updates);
    for (const locale of [zhCN, zhTW, en, ru]) {
      const entries = flatten(locale.cpa_updates);
      expect(Object.keys(entries).sort()).toEqual(Object.keys(reference).sort());
      expect(Object.values(entries).every((value) => value.trim().length > 0)).toBe(true);
      expect(locale.manager_updates.product).toBe('CPAMP');
      expect(locale.manager_updates.title).toBeTruthy();
      const managerEntries = flatten(locale.manager_updates);
      expect(Object.keys(managerEntries).sort()).toEqual(Object.keys(managerRef).sort());
      expect(Object.values(managerEntries).every((value) => value.trim().length > 0)).toBe(true);
    }
  });

  it('shows stage-specific recovery guidance and prioritizes requery during outcome_unknown', async () => {
    await render(
      flowState({
        intent: updateIntent({ phase: 'activate' }),
        stage: 'outcome_unknown',
        recoveredSession: true,
        unresolved: true,
        canPrepare: false,
        canCheck: false,
      })
    );
    const content = text(renderer!.root);
    expect(content).toContain(en.cpa_updates.recovery_title_outcome_unknown);
    expect(content).toContain(en.cpa_updates.recovery_guide_outcome_unknown);
    expect(content).toContain(en.cpa_updates.recovery_advanced_toggle);
    expect(button(en.cpa_updates.requery).props.className).toContain('btn-primary');
  });

  it('explains activation restart interruption while activate is running', async () => {
    await render(
      flowState({
        intent: updateIntent({ phase: 'activate' }),
        stage: 'running',
        unresolved: true,
        canPrepare: false,
        canCheck: false,
      })
    );
    const content = text(renderer!.root);
    expect(content).toContain(en.manager_updates.badge_updating);
    expect(content).toContain('7.1.0 → 7.2.0');
    expect(content).toContain(en.cpa_updates.recovery_guide_running_activate);
  });

  it('renders single-line live prepare progress without nested step boxes or duplicate strings during clean in-page download', async () => {
    await render(
      flowState({
        intent: updateIntent({ phase: 'prepare' }),
        stage: 'running',
        recoveredSession: false,
        prepareProgress: {
          phase: 'downloading',
          receivedBytes: 10 * 1024 * 1024,
          totalBytes: 20 * 1024 * 1024,
        },
        unresolved: true,
        canPrepare: false,
        canCheck: false,
      })
    );
    const content = text(renderer!.root);
    const progressBar = renderer!.root.findByProps({ role: 'progressbar' });
    expect(progressBar.props['aria-valuenow']).toBe(50);
    expect(content).toContain(en.cpa_updates.progress_downloading);
    expect(content).toContain('10.0 MB / 20.0 MB · 50%');
    expect(content).toContain(en.cpa_updates.auto_activate_progress_hint);
    expect(content).not.toContain(en.cpa_updates.flow.running);
    expect(content).not.toContain(en.cpa_updates.check_locked);
    expect(content).not.toContain(en.cpa_updates.recovery_advanced_toggle);
    expect(renderer!.root.findAllByType('button').map(text)).not.toContain(en.cpa_updates.requery);
  });

  it('supports one-click Update Now with upfront confirmation, custom CDN prefix validation, and manual archive upload', async () => {
    const flow = flowState();
    await render(flow);
    await act(async () => {
      renderer!.root.findByProps({ id: 'cpa-prepare-source-cdn' }).props.onClick({});
    });
    const cdnInput = renderer!.root.findByProps({ id: 'cpa-cdn-prefix' });
    await act(async () => {
      cdnInput.props.onChange({ target: { value: 'http://bad.example.com/' } });
    });
    expect(text(renderer!.root)).toContain(en.cpa_updates.cdn_prefix_invalid);
    expect(button(en.cpa_updates.update_now_action).props.disabled).toBe(true);
    await act(async () => {
      cdnInput.props.onChange({ target: { value: 'https://cdn.example.com/' } });
    });
    await click(en.cpa_updates.update_now_action);
    expect(flow.prepare).not.toHaveBeenCalled();
    expect(renderer!.root.findByProps({ role: 'dialog' })).toBeTruthy();
    expect(text(renderer!.root)).toContain(en.cpa_updates.update_now_warning);
    await click(en.cpa_updates.update_now_confirm);
    expect(flow.prepare).toHaveBeenCalledWith({
      sourceMode: 'cdn',
      cdnPrefix: 'https://cdn.example.com/',
      autoActivate: true,
    });

    await act(async () => {
      renderer!.root.findByProps({ id: 'cpa-prepare-source-upload' }).props.onClick({});
    });
    const file = new File(['archive'], 'CLIProxyAPI_8.0.77_linux_amd64.tar.gz', {
      type: 'application/gzip',
    });
    await act(async () => {
      renderer!.root
        .findByProps({ id: 'cpa-upload-archive' })
        .props.onChange({ target: { files: [file] } });
    });
    await click(en.cpa_updates.upload_update_now_action);
    expect(flow.prepareUpload).not.toHaveBeenCalled();
    await click(en.cpa_updates.update_now_confirm);
    expect(flow.prepareUpload).toHaveBeenCalledWith(file, { autoActivate: true });
  });

  it('blocks empty/oversize upload files, requires new selection after upload, and rejects disallowed CDN prefixes', async () => {
    const flow = flowState();
    await render(flow);

    await act(async () => {
      renderer!.root.findByProps({ id: 'cpa-prepare-source-cdn' }).props.onClick({});
    });
    const cdnInput = renderer!.root.findByProps({ id: 'cpa-cdn-prefix' });
    for (const badPrefix of [
      'https://127.0.0.1/',
      'https://198.18.0.1/',
      'https://[::ffff:127.0.0.1]/',
      'https://cdn.example.com/../x',
      'https://cdn.example.com/%2e/x',
    ]) {
      await act(async () => {
        cdnInput.props.onChange({ target: { value: badPrefix } });
      });
      expect(text(renderer!.root)).toContain(en.cpa_updates.cdn_prefix_invalid);
      expect(button(en.cpa_updates.update_now_action).props.disabled).toBe(true);
    }

    await act(async () => {
      renderer!.root.findByProps({ id: 'cpa-prepare-source-upload' }).props.onClick({});
    });
    const fileInput = () => renderer!.root.findByProps({ id: 'cpa-upload-archive' });

    const emptyFile = new File([], 'empty.tar.gz', { type: 'application/gzip' });
    await act(async () => {
      fileInput().props.onChange({ target: { files: [emptyFile] } });
    });
    expect(text(renderer!.root)).toContain(en.cpa_updates.upload_file_empty);
    expect(button(en.cpa_updates.upload_update_now_action).props.disabled).toBe(true);

    const oversizeFile = { name: 'huge.tar.gz', size: CPA_UPDATE_MAX_UPLOAD_BYTES + 1 } as File;
    await act(async () => {
      fileInput().props.onChange({ target: { files: [oversizeFile] } });
    });
    expect(text(renderer!.root)).toContain(en.cpa_updates.upload_file_too_large);
    expect(button(en.cpa_updates.upload_update_now_action).props.disabled).toBe(true);

    const validFile = new File(['archive'], 'valid.tar.gz', { type: 'application/gzip' });
    await act(async () => {
      fileInput().props.onChange({ target: { files: [validFile] } });
    });
    expect(button(en.cpa_updates.upload_update_now_action).props.disabled).toBe(false);
    await click(en.cpa_updates.upload_update_now_action);
    await click(en.cpa_updates.update_now_confirm);
    expect(flow.prepareUpload).toHaveBeenCalledExactlyOnceWith(validFile, { autoActivate: true });
    // After submission / confirmed failure, a new file selection is required.
    await render(
      flowState({
        intent: updateIntent({ phase: 'prepare', source_mode: 'upload' }),
        stage: 'confirmed_failed',
        failureCode: 'archive_too_large',
      })
    );
    expect(text(renderer!.root)).toContain(en.cpa_updates.failures.archive_too_large);
    expect(button(en.cpa_updates.upload_update_now_action).props.disabled).toBe(true);
  });

  it('shows upload navigation hint during active upload and hides retry_same for lost upload prepare', async () => {
    const uploadIntent = updateIntent({ phase: 'prepare', source_mode: 'upload' });
    await render(
      flowState({
        intent: uploadIntent,
        stage: 'submitting',
        recoveredSession: false,
        unresolved: true,
        canPrepare: false,
        canCheck: false,
        prepareProgress: { phase: 'uploading', receivedBytes: 512, totalBytes: 1024 },
      })
    );
    expect(text(renderer!.root)).toContain(en.cpa_updates.upload_leave_hint);
    expect(text(renderer!.root)).not.toContain(en.cpa_updates.leave_hint);

    await render(
      flowState({
        intent: uploadIntent,
        stage: 'not_found',
        recoveredSession: true,
        unresolved: true,
        canPrepare: false,
        canCheck: false,
        canRetry: false,
      })
    );
    expect(text(renderer!.root)).toContain(en.cpa_updates.recovery_guide_not_found_upload);
    expect(renderer!.root.findAllByType('button').map(text)).not.toContain(
      en.cpa_updates.retry_same
    );
  });

  it.each([
    'release_metadata_unavailable',
    'upload_read_failed',
    'invalid_archive',
    'binary_missing',
    'checksum_mismatch',
  ] as const)('renders localized failure text for %s', async (failureCode) => {
    await render(
      flowState({
        intent: updateIntent({ phase: 'prepare' }),
        stage: 'confirmed_failed',
        failureCode,
      })
    );
    expect(text(renderer!.root)).toContain(en.cpa_updates.failures[failureCode]);
  });

  it('shows baseline upgrade hint and adopts bundled baseline through confirmation modal', async () => {
    const adoptBaseline = vi.fn().mockResolvedValue(undefined);
    await render(
      flowState({
        status: updateStatus({
          state: 'up_to_date',
          baseline: {
            pinned_version: '6.9.26',
            pinned_artifact_id: 'sha256:' + 'e'.repeat(64),
            bundled_available: true,
            adopt_baseline_available: true,
            baseline_upgrade_available: true,
          },
        }),
        canPrepare: false,
        adoptBaseline,
      })
    );
    expect(text(renderer!.root)).toContain('6.9.26');
    await click(en.cpa_updates.adopt_baseline_action.replace('{{version}}', '6.9.26'));
    expect(renderer!.root.findByProps({ role: 'dialog' })).toBeTruthy();
    await click(en.cpa_updates.adopt_baseline_confirm);
    expect(adoptBaseline).toHaveBeenCalledOnce();
  });

  it('renders Apple-style single-row calm plaque when up_to_date and progressive callout when update_available', async () => {
    await render(flowState());
    const content = text(renderer!.root);
    expect(content).not.toContain(en.cpa_updates.description);
    expect(content).toContain('7.1.0 → 7.2.0');
    expect(content).toContain(en.manager_updates.available_badge);
    expect(content).toContain(en.cpa_updates.embedded);
    expect(content).toContain(en.manager_updates.stable);
    expect(content).toContain(
      en.cpa_updates.callout_available_title.replace('{{version}}', '7.2.0')
    );
    expect(content).toContain(en.cpa_updates.callout_available_hint);
    expect(renderer!.root.findAllByType('dl')).toHaveLength(0);

    // Calm up-to-date plaque omits inset progressive-disclosure region completely
    await render(
      flowState({
        status: updateStatus({ state: 'up_to_date', target_version: '7.1.0' }),
        canPrepare: false,
      })
    );
    expect(text(renderer!.root)).toContain(en.manager_updates.badge_latest);
    expect(text(renderer!.root)).toContain(en.cpa_updates.up_to_date);
    expect(
      renderer!.root.findAll(
        (node) =>
          typeof node.props?.className === 'string' && node.props.className.includes('plaqueInset')
      )
    ).toHaveLength(0);

    await render(
      flowState({
        status: updateStatus({ state: 'ahead_of_stable' }),
        canPrepare: false,
      })
    );
    expect(text(renderer!.root)).toContain(en.manager_updates.badge_ahead);

    await render(
      flowState({
        status: updateStatus({ state: 'never_checked', target_version: undefined }),
        canPrepare: false,
      })
    );
    expect(text(renderer!.root)).toContain(en.manager_updates.badge_pending);

    await render(
      flowState({
        status: updateStatus({ stale: true }),
        canPrepare: false,
      })
    );
    expect(text(renderer!.root)).toContain(en.manager_updates.badge_attention);

    await render(
      flowState({
        status: updateStatus({ mode: 'external', state: 'managed_externally' }),
        canPrepare: false,
        canCheck: false,
      })
    );
    expect(text(renderer!.root)).toContain(en.cpa_updates.managed_externally);
    expect(text(renderer!.root)).toContain(en.cpa_updates.external_hint);
    expect(
      renderer!.root.findAll(
        (node) =>
          typeof node.props?.className === 'string' && node.props.className.includes('plaqueInset')
      )
    ).toHaveLength(0);
  });

  it('shows the successful check time in both embedded layouts, but not for external CPA', async () => {
    const validTimestamp = '2026-09-18T12:00:00Z';
    const expectedFormatted = formatDateTime(new Date(validTimestamp), 'en');
    await render(flowState({ status: updateStatus({ last_success_at: validTimestamp }) }));
    expect(text(renderer!.root)).toContain(
      en.manager_updates.last_successful_check.replace('{{time}}', expectedFormatted)
    );

    await act(async () => {
      renderer!.update(
        <CPAUpdateCard
          flow={flowState({ status: updateStatus({ last_success_at: validTimestamp }) })}
          hideHeaderCheck
        />
      );
    });
    expect(text(renderer!.root)).toContain(expectedFormatted);
    expect(renderer!.root.findAllByType('button').map(text)).not.toContain(en.cpa_updates.check);

    await render(
      flowState({ status: updateStatus({ last_success_at: '0001-01-01T00:00:00Z' }) })
    );
    expect(text(renderer!.root)).toContain(en.manager_updates.not_checked);
    expect(text(renderer!.root)).not.toContain('Last successful check:');

    await render(flowState({ status: updateStatus({ last_success_at: '' }) }));
    expect(text(renderer!.root)).toContain(en.manager_updates.not_checked);

    await render(
      flowState({
        status: updateStatus({
          mode: 'external',
          state: 'managed_externally',
          last_success_at: validTimestamp,
        }),
        canCheck: false,
      })
    );
    expect(text(renderer!.root)).not.toContain(expectedFormatted);
    expect(text(renderer!.root)).not.toContain(en.manager_updates.not_checked);

    await render(flowState({ available: false, initialized: true }));
    expect(text(renderer!.root)).not.toContain(en.manager_updates.not_checked);

    const checkFlow = flowState();
    await render(checkFlow);
    await click(en.cpa_updates.check);
    expect(checkFlow.check).toHaveBeenCalledTimes(1);

    await act(async () => {
      renderer!.update(<CPAUpdateCard flow={checkFlow} disabledByRecovery />);
    });
    expect(button(en.cpa_updates.check).props.disabled).toBe(true);
  });

  it('collapses context_changed + stale into a single banner with inline forget action and calm subtitle', async () => {
    const record = { raw: JSON.stringify(updateIntent({ phase: 'prepare' })) };
    const flow = flowState({
      status: updateStatus({ state: 'update_available', stale: true }),
      intent: updateIntent({ phase: 'prepare' }),
      recoveryRecord: record,
      stage: 'context_changed',
      unresolved: true,
      canCheck: false,
      canPrepare: false,
    });
    await render(flow);
    const content = text(renderer!.root);
    expect(content).toContain(en.cpa_updates.recovery_title_context_changed);
    expect(content).not.toContain(en.cpa_updates.stale);
    expect(content).not.toContain(en.cpa_updates.update_available);
    expect(content).not.toContain(en.cpa_updates.recovery_advanced_toggle);
    expect(button(en.cpa_updates.requery).props.className).toContain('btn-secondary');

    await click(en.cpa_updates.forget);
    expect(flow.forget).not.toHaveBeenCalled();
    await click(en.cpa_updates.forget_confirm);
    expect(flow.forget).toHaveBeenCalledExactlyOnceWith(record);
  });

  it('does not show stale warning when CPA running version is unknown_version even if backend flags stale', async () => {
    const flow = flowState({
      status: updateStatus({
        current_version: '8.3.4-custom',
        state: 'unknown_version',
        stale: true,
        last_success_at: '0001-01-01T00:00:00Z',
      }),
    });
    await render(flow);
    const content = text(renderer!.root);
    expect(content).toContain(en.cpa_updates.unknown_version);
    expect(content).not.toContain(en.cpa_updates.stale);
  });

  it('offers one-click CDN preset chips in CDN mode and submits selected preset', async () => {
    const flow = flowState();
    await act(async () => {
      renderer = create(
        <CPAUpdateCard
          flow={flow}
          hostPlatform="linux/amd64"
          cdnPresets={['https://ghfast.top/', 'https://gh-proxy.com/']}
        />
      );
    });

    await act(async () => {
      renderer!.root.findByProps({ id: 'cpa-prepare-source-cdn' }).props.onClick({});
    });
    expect(button('https://ghfast.top/')).toBeDefined();
    expect(button('https://gh-proxy.com/')).toBeDefined();
    expect(button(en.cpa_updates.update_now_action).props.disabled).toBe(true);

    await click('https://ghfast.top/');
    expect(renderer!.root.findByProps({ id: 'cpa-cdn-prefix' }).props.value).toBe(
      'https://ghfast.top/'
    );
    expect(button(en.cpa_updates.update_now_action).props.disabled).toBe(false);

    await click(en.cpa_updates.update_now_action);
    await click(en.cpa_updates.update_now_confirm);
    expect(flow.prepare).toHaveBeenCalledWith({
      sourceMode: 'cdn',
      cdnPrefix: 'https://ghfast.top/',
      autoActivate: true,
    });
  });

  it('shows offline CPA download guidance links and blocks wrong CPAMP or mismatched-arch uploads while allowing custom tar.gz', async () => {
    const flow = flowState({
      status: updateStatus({ state: 'update_available', target_version: '8.1.18' }),
    });
    await act(async () => {
      renderer = create(
        <CPAUpdateCard
          flow={flow}
          hostPlatform="linux/arm64"
          cdnPresets={['https://ghfast.top/']}
        />
      );
    });

    await act(async () => {
      renderer!.root.findByProps({ id: 'cpa-prepare-source-upload' }).props.onClick({});
    });

    const arm64Guide = renderer!.root.findByProps({
      'data-testid': 'offline-cpa-package-guide',
    });
    const expectedArm64Url =
      'https://github.com/router-for-me/CLIProxyAPI/releases/download/v8.1.18/CLIProxyAPI_8.1.18_linux_aarch64.tar.gz';
    const expectedArm64Mirror = `https://ghfast.top/${expectedArm64Url}`;
    expect(text(arm64Guide)).toContain('CLIProxyAPI_8.1.18_linux_aarch64.tar.gz');
    expect(text(arm64Guide)).toContain('linux/arm64');
    expect(text(arm64Guide)).toContain(en.cpa_updates.offline_package_note);
    const directLink = arm64Guide.find(
      (node) => node.type === 'a' && node.props.href === expectedArm64Url
    );
    expect(directLink.props.target).toBe('_blank');
    expect(directLink.props.rel).toBe('noopener noreferrer');
    const mirrorLink = arm64Guide.find(
      (node) => node.type === 'a' && node.props.href === expectedArm64Mirror
    );
    expect(mirrorLink.props.target).toBe('_blank');
    expect(mirrorLink.props.rel).toBe('noopener noreferrer');

    const fileInput = () => renderer!.root.findByProps({ id: 'cpa-upload-archive' });

    // Reject CPAMP slot archive.
    const cpampSlotPkg = new File(['x'], 'cpamp-slot_v2.0.0-beta.3_linux_arm64.tar.gz', {
      type: 'application/gzip',
    });
    await act(async () => {
      fileInput().props.onChange({ target: { files: [cpampSlotPkg] } });
    });
    expect(text(renderer!.root)).toContain(en.cpa_updates.upload_wrong_cpamp_package);
    expect(button(en.cpa_updates.upload_update_now_action).props.disabled).toBe(true);

    // Reject CPAMP native installer.
    const cpampNativePkg = new File(['x'], 'cpamp-native-v2_v2.0.0-beta.3_linux_arm64.tar.gz', {
      type: 'application/gzip',
    });
    await act(async () => {
      fileInput().props.onChange({ target: { files: [cpampNativePkg] } });
    });
    expect(text(renderer!.root)).toContain(en.cpa_updates.upload_wrong_cpamp_package);
    expect(button(en.cpa_updates.upload_update_now_action).props.disabled).toBe(true);

    // Reject amd64 CPA archive on linux/arm64 host.
    const amd64CpaPkg = new File(['x'], 'CLIProxyAPI_8.1.18_linux_amd64.tar.gz', {
      type: 'application/gzip',
    });
    await act(async () => {
      fileInput().props.onChange({ target: { files: [amd64CpaPkg] } });
    });
    expect(text(renderer!.root)).toContain(
      en.cpa_updates.upload_arch_mismatch
        .replace('{{expected}}', 'linux/arm64')
        .replace('{{actual}}', 'linux/amd64')
    );
    expect(button(en.cpa_updates.upload_update_now_action).props.disabled).toBe(true);

    // Allow matching aarch64 CPA archive.
    const aarch64CpaPkg = new File(['x'], 'CLIProxyAPI_8.1.18_linux_aarch64.tar.gz', {
      type: 'application/gzip',
    });
    await act(async () => {
      fileInput().props.onChange({ target: { files: [aarch64CpaPkg] } });
    });
    expect(text(renderer!.root)).not.toContain('Architecture mismatch');
    expect(button(en.cpa_updates.upload_update_now_action).props.disabled).toBe(false);

    // Switch hostPlatform to linux/amd64 and verify aarch64 + arm64 CPA archives are blocked while custom tar.gz is allowed.
    await act(async () => {
      renderer!.update(
        <CPAUpdateCard
          flow={flow}
          hostPlatform="linux/amd64"
          cdnPresets={['https://ghfast.top/']}
        />
      );
    });
    expect(text(renderer!.root)).toContain(
      en.cpa_updates.upload_arch_mismatch
        .replace('{{expected}}', 'linux/amd64')
        .replace('{{actual}}', 'linux/arm64')
    );
    expect(button(en.cpa_updates.upload_update_now_action).props.disabled).toBe(true);

    const arm64AliasPkg = new File(['x'], 'CLIProxyAPI_8.1.18_linux_arm64.tar.gz', {
      type: 'application/gzip',
    });
    await act(async () => {
      fileInput().props.onChange({ target: { files: [arm64AliasPkg] } });
    });
    expect(text(renderer!.root)).toContain(
      en.cpa_updates.upload_arch_mismatch
        .replace('{{expected}}', 'linux/amd64')
        .replace('{{actual}}', 'linux/arm64')
    );
    expect(button(en.cpa_updates.upload_update_now_action).props.disabled).toBe(true);

    const customPkg = new File(['x'], 'cpa.tar.gz', { type: 'application/gzip' });
    await act(async () => {
      fileInput().props.onChange({ target: { files: [customPkg] } });
    });
    expect(text(renderer!.root)).not.toContain('Architecture mismatch');
    expect(text(renderer!.root)).not.toContain(en.cpa_updates.upload_wrong_cpamp_package);
    expect(button(en.cpa_updates.upload_update_now_action).props.disabled).toBe(false);
    expect(flow.prepareUpload).not.toHaveBeenCalled();

    // Without hostPlatform, offline guide falls back to generic pattern and Releases link without direct download links.
    await act(async () => {
      renderer!.update(<CPAUpdateCard flow={flow} />);
    });
    const fallbackGuide = renderer!.root.findByProps({
      'data-testid': 'offline-cpa-package-guide',
    });
    expect(text(fallbackGuide)).toContain('CLIProxyAPI_8.1.18_linux_<amd64|aarch64>.tar.gz');
    expect(
      fallbackGuide.findAll(
        (node) =>
          node.type === 'a' &&
          typeof node.props.href === 'string' &&
          node.props.href.includes('/releases/download/')
      )
    ).toHaveLength(0);
    expect(
      fallbackGuide.find(
        (node) =>
          node.type === 'a' &&
          node.props.href === 'https://github.com/router-for-me/CLIProxyAPI/releases'
      )
    ).toBeDefined();
  });

  it('supports custom mirror prefix synced with CDN tab, fail-closed invalid mirror, copy download link, and duplicate-download suffix arch validation', async () => {
    copyMock.mockReset();
    copyMock.mockResolvedValue(true);
    const flow = flowState({
      status: updateStatus({
        state: 'update_available',
        current_version: '8.1.29',
        target_version: '8.1.18',
      }),
    });
    await act(async () => {
      renderer = create(
        <CPAUpdateCard
          flow={flow}
          hostPlatform="linux/amd64"
          cdnPresets={['https://ghfast.top/', 'https://gh-proxy.com/']}
        />
      );
    });

    await act(async () => {
      renderer!.root.findByProps({ id: 'cpa-prepare-source-upload' }).props.onClick({});
    });

    const expectedDirectUrl =
      'https://github.com/router-for-me/CLIProxyAPI/releases/download/v8.1.18/CLIProxyAPI_8.1.18_linux_amd64.tar.gz';
    const guide = () =>
      renderer!.root.findByProps({ 'data-testid': 'offline-cpa-package-guide' });

    const mirrorLink = () =>
      guide().find(
        (node) =>
          node.type === 'a' &&
          typeof node.props.href === 'string' &&
          node.props.href.includes(expectedDirectUrl) &&
          node.props.href !== expectedDirectUrl
      );
    expect(mirrorLink().props.href).toBe(`https://ghfast.top/${expectedDirectUrl}`);
    expect(text(mirrorLink())).toContain('Mirror (ghfast.top)');

    // Copy link copies active mirror URL and shows copied feedback.
    const copyBtn = guide().find(
      (node) => node.type === 'button' && text(node).includes(en.cpa_updates.offline_package_copy_link)
    );
    await act(async () => {
      await copyBtn.props.onClick();
    });
    expect(copyMock).toHaveBeenCalledWith(`https://ghfast.top/${expectedDirectUrl}`);
    expect(text(guide())).toContain(en.common.copied);

    // Custom mirror toggle starts collapsed, expands, updates preset & custom prefix, and syncs to CDN tab.
    const toggleBtn = () =>
      guide().find(
        (node) =>
          node.type === 'button' &&
          text(node).includes(en.cpa_updates.offline_package_customize_mirror)
      );
    expect(toggleBtn().props['aria-expanded']).toBe(false);
    await act(async () => {
      toggleBtn().props.onClick();
    });
    expect(toggleBtn().props['aria-expanded']).toBe(true);

    const secondPreset = guide().find(
      (node) => node.type === 'button' && text(node) === 'https://gh-proxy.com/'
    );
    await act(async () => {
      secondPreset.props.onClick();
    });
    expect(mirrorLink().props.href).toBe(`https://gh-proxy.com/${expectedDirectUrl}`);
    expect(text(mirrorLink())).toContain('Mirror (gh-proxy.com)');

    await act(async () => {
      guide()
        .find((node) => node.type === 'input' && node.props.type === 'url')
        .props.onChange({ target: { value: 'https://mirror.example.com/cpa' } });
    });
    expect(mirrorLink().props.href).toBe(`https://mirror.example.com/cpa/${expectedDirectUrl}`);
    expect(text(mirrorLink())).toContain('Mirror (mirror.example.com)');

    // Verify sync with CPA card CDN tab.
    await act(async () => {
      renderer!.root.findByProps({ id: 'cpa-prepare-source-cdn' }).props.onClick({});
    });
    expect(renderer!.root.findByProps({ id: 'cpa-cdn-prefix' }).props.value).toBe(
      'https://mirror.example.com/cpa'
    );

    // Switch back to upload and enter an invalid custom mirror prefix: fails closed without falling back.
    await act(async () => {
      renderer!.root.findByProps({ id: 'cpa-prepare-source-upload' }).props.onClick({});
    });
    await act(async () => {
      guide()
        .find((node) => node.type === 'input' && node.props.type === 'url')
        .props.onChange({ target: { value: 'http://127.0.0.1/' } });
    });
    expect(text(guide())).toContain(en.cpa_updates.cdn_prefix_invalid);
    expect(
      guide().findAll(
        (node) =>
          node.type === 'a' &&
          typeof node.props.href === 'string' &&
          node.props.href.includes(expectedDirectUrl) &&
          node.props.href !== expectedDirectUrl
      )
    ).toHaveLength(0);

    copyMock.mockClear();
    const fallbackCopyBtn = guide().find(
      (node) =>
        node.type === 'button' &&
        (text(node).includes(en.cpa_updates.offline_package_copy_link) ||
          text(node).includes(en.common.copied))
    );
    await act(async () => {
      await fallbackCopyBtn.props.onClick();
    });
    expect(copyMock).toHaveBeenCalledWith(expectedDirectUrl);

    const resetBtn = guide().find(
      (node) => node.type === 'button' && text(node) === en.common.reset
    );
    await act(async () => {
      resetBtn.props.onClick();
    });
    expect(mirrorLink().props.href).toBe(`https://ghfast.top/${expectedDirectUrl}`);

    // Duplicate-download suffix validation: blocks arm64 "(1)" on amd64 host and allows amd64 "(1)".
    const wrongArchDup = new File(['x'], 'CLIProxyAPI_8.1.18_linux_arm64 (1).tar.gz', {
      type: 'application/gzip',
    });
    await act(async () => {
      renderer!.root
        .findByProps({ id: 'cpa-upload-archive' })
        .props.onChange({ target: { files: [wrongArchDup] } });
    });
    expect(text(renderer!.root)).toContain(
      en.cpa_updates.upload_arch_mismatch
        .replace('{{expected}}', 'linux/amd64')
        .replace('{{actual}}', 'linux/arm64')
    );
    expect(button(en.cpa_updates.upload_update_now_action).props.disabled).toBe(true);

    const matchingArchDup = new File(['x'], 'CLIProxyAPI_8.1.18_linux_amd64 (1).tar.gz', {
      type: 'application/gzip',
    });
    await act(async () => {
      renderer!.root
        .findByProps({ id: 'cpa-upload-archive' })
        .props.onChange({ target: { files: [matchingArchDup] } });
    });
    expect(text(renderer!.root)).not.toContain('Architecture mismatch');
    expect(button(en.cpa_updates.upload_update_now_action).props.disabled).toBe(false);
  });

  it('keeps auto-opened CPA mirror editor open during incremental correction from invalid CDN prefix and guards unmounted copy callbacks', async () => {
    copyMock.mockReset();
    const flow = flowState({
      status: updateStatus({
        state: 'update_available',
        current_version: '8.1.29',
        target_version: '8.1.18',
      }),
    });
    await act(async () => {
      renderer = create(
        <CPAUpdateCard
          flow={flow}
          hostPlatform="linux/amd64"
          cdnPresets={['https://ghfast.top/', 'https://gh-proxy.com/']}
        />
      );
    });

    // Enter invalid prefix in CDN tab, then switch to manual upload (editor auto-opens).
    await act(async () => {
      renderer!.root.findByProps({ id: 'cpa-prepare-source-cdn' }).props.onClick({});
    });
    await act(async () => {
      renderer!.root
        .findByProps({ id: 'cpa-cdn-prefix' })
        .props.onChange({ target: { value: 'http://invalid.local' } });
    });
    await act(async () => {
      renderer!.root.findByProps({ id: 'cpa-prepare-source-upload' }).props.onClick({});
    });

    const guide = () =>
      renderer!.root.findByProps({ 'data-testid': 'offline-cpa-package-guide' });
    const findUrlInput = () =>
      guide().findAll((node) => node.type === 'input' && node.props.type === 'url');
    expect(findUrlInput()).toHaveLength(1);

    // Correcting to a valid prefix keeps editor mounted until explicitly closed.
    await act(async () => {
      findUrlInput()[0].props.onChange({ target: { value: 'https://mirror.example.com' } });
    });
    expect(findUrlInput()).toHaveLength(1);
    await act(async () => {
      findUrlInput()[0].props.onChange({ target: { value: 'https://mirror.example.com/cpa/' } });
    });
    expect(findUrlInput()).toHaveLength(1);

    const toggleBtn = guide().find(
      (node) =>
        node.type === 'button' &&
        text(node).includes(en.cpa_updates.offline_package_customize_mirror)
    );
    await act(async () => {
      toggleBtn.props.onClick();
    });
    expect(findUrlInput()).toHaveLength(0);

    // Deferred copyToClipboard resolving after unmount must not schedule a timer or throw.
    let resolveCopy!: (value: boolean) => void;
    copyMock.mockImplementationOnce(
      () =>
        new Promise<boolean>((resolve) => {
          resolveCopy = resolve;
        })
    );
    const setTimeoutSpy = vi.spyOn(globalThis, 'setTimeout');
    setTimeoutSpy.mockClear();
    const copyBtn = guide().find(
      (node) => node.type === 'button' && text(node).includes(en.cpa_updates.offline_package_copy_link)
    );
    const pendingCopy = copyBtn.props.onClick();
    await act(async () => {
      renderer!.unmount();
      renderer = undefined;
    });
    await act(async () => {
      resolveCopy(true);
      await pendingCopy;
    });
    expect(setTimeoutSpy).not.toHaveBeenCalled();
    setTimeoutSpy.mockRestore();
  });
  it('keeps cpa_updates locale keys and placeholders aligned across en, zh-CN, zh-TW, and ru and matches CPAMP source tab labels', () => {
    const locales = [
      ['en', en],
      ['zh-CN', zhCN],
      ['zh-TW', zhTW],
      ['ru', ru],
    ] as const;
    const extractPlaceholders = (value: string) =>
      Array.from(value.matchAll(/\{\{[^}]+\}\}/g), (match) => match[0]).sort();
    const assertSectionParity = (
      enNode: Record<string, unknown>,
      locNode: Record<string, unknown>,
      prefix: string
    ) => {
      const keys = Object.keys(enNode).sort();
      expect(Object.keys(locNode).sort(), `${prefix} keys`).toEqual(keys);
      for (const key of keys) {
        const enVal = enNode[key];
        const locVal = locNode[key];
        if (typeof enVal === 'string') {
          expect(typeof locVal, `${prefix}.${key} type`).toBe('string');
          expect(extractPlaceholders(locVal as string), `${prefix}.${key} placeholders`).toEqual(
            extractPlaceholders(enVal)
          );
        } else if (enVal && typeof enVal === 'object') {
          expect(locVal && typeof locVal === 'object', `${prefix}.${key} object`).toBe(true);
          assertSectionParity(
            enVal as Record<string, unknown>,
            locVal as Record<string, unknown>,
            `${prefix}.${key}`
          );
        }
      }
    };
    for (const [name, locale] of locales) {
      assertSectionParity(
        en.cpa_updates as unknown as Record<string, unknown>,
        locale.cpa_updates as unknown as Record<string, unknown>,
        `${name}.cpa_updates`
      );
      expect(locale.cpa_updates.source_github, `${name} source_github`).toBe(
        locale.manager_updates.slot_source_github
      );
      expect(locale.cpa_updates.source_cdn, `${name} source_cdn`).toBe(
        locale.manager_updates.slot_source_cdn
      );
      expect(locale.cpa_updates.source_upload, `${name} source_upload`).toBe(
        locale.manager_updates.slot_source_upload
      );
    }
  });
});
