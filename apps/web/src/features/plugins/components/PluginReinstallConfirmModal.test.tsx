import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import enLocale from '@/i18n/locales/en.json';
import { Button } from '@/components/ui/Button';
import { PluginReinstallConfirmModal } from './PluginReinstallConfirmModal';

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

const extractText = (node: unknown): string => {
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(extractText).join(' ');
  if (node && typeof node === 'object' && 'children' in node) {
    return extractText(node.children);
  }
  return '';
};

describe('PluginReinstallConfirmModal', () => {
  let renderer: ReactTestRenderer | undefined;

  beforeEach(async () => {
    await i18n.changeLanguage('en');
  });

  afterEach(async () => {
    if (renderer) {
      await act(async () => {
        renderer?.unmount();
      });
      renderer = undefined;
    }
  });

  it('displays plugin identity, confirmed/target sources, versions, subpath repo, and all destructive reinstall disclosures', () => {
    const onClose = vi.fn();
    const onConfirm = vi.fn();

    act(() => {
      renderer = create(
        <PluginReinstallConfirmModal
          open
          pluginName="WorkBuddy"
          pluginId="workbuddy"
          currentSourceLabel="CPAMP Plugins Store"
          targetSourceLabel="CPAMP Plugins Store"
          repositoryDisplay="xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/cpa-manager-plus"
          repositoryUrl="https://github.com/xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/cpa-manager-plus"
          currentVersion="v1.0.0"
          targetVersion="v1.2.0"
          thirdPartyFollowUp={false}
          submitting={false}
          onClose={onClose}
          onConfirm={onConfirm}
        />
      );
    });

    const text = extractText(renderer!.toJSON());
    expect(text).toContain('WorkBuddy');
    expect(text).toContain('workbuddy');
    expect(text).toContain('CPAMP Plugins Store');
    expect(text).toContain(
      'xinghaix/CLIProxyAPI-Plugins-Store/tree/main/plugins/cpa-manager-plus'
    );
    expect(text).toContain('v1.0.0');
    expect(text).toContain('v1.2.0');
    expect(text).toContain(enLocale.plugin_store.reinstall_destructive_banner);
    expect(text).toContain(enLocale.plugin_store.reinstall_risk_delete_files_config);
    expect(text).toContain(enLocale.plugin_store.reinstall_risk_install_may_fail);
    expect(text).toContain(enLocale.plugin_store.reinstall_risk_reenter_settings);
    expect(text).toContain(enLocale.plugin_store.reinstall_risk_private_data);

    const buttons = renderer!.root.findAllByType(Button);
    const cancelBtn = buttons.find((b) => extractText(b).includes(enLocale.common.cancel));
    const confirmBtn = buttons.find((b) =>
      extractText(b).includes(enLocale.plugin_store.reinstall_confirm_action)
    );
    expect(cancelBtn).toBeDefined();
    expect(confirmBtn).toBeDefined();

    act(() => {
      cancelBtn!.props.onClick();
      confirmBtn!.props.onClick();
    });
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  it('uses third-party continuation label when thirdPartyFollowUp is enabled', () => {
    act(() => {
      renderer = create(
        <PluginReinstallConfirmModal
          open
          pluginName="Third Party"
          pluginId="third-party"
          currentSourceLabel="Community"
          targetSourceLabel="Community"
          repositoryDisplay="acme/third-party"
          currentVersion="v0.9.0"
          targetVersion="v1.0.0"
          thirdPartyFollowUp
          submitting={false}
          onClose={vi.fn()}
          onConfirm={vi.fn()}
        />
      );
    });

    const text = extractText(renderer!.toJSON());
    expect(text).toContain(enLocale.plugin_store.reinstall_continue_third_party);
  });
});
