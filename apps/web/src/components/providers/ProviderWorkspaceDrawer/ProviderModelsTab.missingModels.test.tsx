import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { describe, expect, it, vi } from 'vitest';
import { ProviderModelsTab, type ProviderModelsTabProps } from './ProviderModelsTab';
import type { ProviderDrawerFormState } from './useProviderDrawerEditor';

const createBaseForm = (): ProviderDrawerFormState => ({
  name: 'demo-openai',
  apiKey: '',
  authIndex: '',
  prefix: '',
  baseUrl: 'https://api.example.com/v1',
  proxyUrl: '',
  websockets: false,
  disableCooling: 'inherit',
  rebuildMidSystemMessage: false,
  cloakSensitiveWordsInput: '',
  headers: [{ key: '', value: '' }],
  modelEntries: [
    {
      name: 'gpt-4.1',
      alias: 'prod-4.1',
      inputModalities: ['text', 'image'],
      outputModalities: ['text'],
    },
    { name: 'gpt-3.5-turbo', alias: 'production' },
    { name: 'gpt-3.5-turbo', alias: 'development' },
  ],
  excludedText: '',
  apiKeyEntries: [{ apiKey: 'sk-test', proxyUrl: '', authIndex: '' }],
  testModel: 'gpt-4.1',
});

const createBaseProps = (overrides: Partial<ProviderModelsTabProps> = {}): ProviderModelsTabProps => ({
  mode: 'view-edit',
  activeKind: 'openai',
  form: createBaseForm(),
  setForm: vi.fn(),
  saving: false,
  actionsDisabled: false,
  configuredModelCount: 3,
  modelDiscoveryOpen: true,
  setModelDiscoveryOpen: vi.fn(),
  modelDiscoveryEndpoint: 'https://api.example.com/v1/models',
  discoveredModels: [{ name: 'gpt-4.1' }, { name: 'gpt-4o-mini' }],
  modelsLoaded: true,
  modelDiscoveryFetching: false,
  modelDiscoveryError: '',
  modelDiscoverySearch: '',
  setModelDiscoverySearch: vi.fn(),
  modelDiscoverySelected: new Set<string>(),
  discoveredModelsFiltered: [{ name: 'gpt-4.1' }, { name: 'gpt-4o-mini' }],
  configuredModelNames: new Set(['gpt-4.1', 'gpt-3.5-turbo']),
  visibleDiscoverableModelNames: ['gpt-4o-mini'],
  allVisibleSelected: false,
  toggleModelDiscoverySelection: vi.fn(),
  handleSelectVisibleModels: vi.fn(),
  handleClearModelDiscoverySelection: vi.fn(),
  fetchModelDiscovery: vi.fn(async () => {}),
  applySelectedDiscoveredModels: vi.fn(),
  canRemoveMissingModels: true,
  missingConfiguredModels: [
    {
      id: 'entry:1',
      entryIndex: 1,
      key: 'gpt-3.5-turbo',
      name: 'gpt-3.5-turbo',
      alias: 'production',
    },
    {
      id: 'entry:2',
      entryIndex: 2,
      key: 'gpt-3.5-turbo',
      name: 'gpt-3.5-turbo',
      alias: 'development',
    },
  ],
  missingModelsSelected: new Set<string>(),
  allMissingModelsSelected: false,
  toggleMissingModelSelection: vi.fn(),
  handleSelectAllMissingModels: vi.fn(),
  handleClearMissingModelSelection: vi.fn(),
  removeSelectedMissingModels: vi.fn(),
  ...overrides,
});

// Buttons inside missing models panel: [0] select/clear all, [1] remove selected

describe('ProviderModelsTab missing models cleanup', () => {
  it('starts with nothing selected (remove button disabled) and toggles individual entry ids', () => {
    const toggleMissingModelSelection = vi.fn();
    const handleSelectAllMissingModels = vi.fn();
    const props = createBaseProps({
      toggleMissingModelSelection,
      handleSelectAllMissingModels,
    });

    let renderer: ReactTestRenderer | null = null;
    act(() => {
      renderer = create(<ProviderModelsTab {...props} />);
    });

    const panel = renderer!.root.findByProps({ 'data-testid': 'drawer-missing-models-panel' });
    const checkboxes = panel.findAllByType('input').filter((node) => node.props.type === 'checkbox');
    expect(checkboxes).toHaveLength(2);
    expect(checkboxes[0].props.checked).toBe(false);
    expect(checkboxes[1].props.checked).toBe(false);

    const buttons = panel.findAllByType('button');
    expect(buttons).toHaveLength(2);
    expect(buttons[1].props.disabled).toBe(true);

    act(() => {
      checkboxes[0].props.onChange({ target: { checked: true } });
    });
    expect(toggleMissingModelSelection).toHaveBeenCalledWith('entry:1');

    act(() => {
      buttons[0].props.onClick();
    });
    expect(handleSelectAllMissingModels).toHaveBeenCalledTimes(1);

    act(() => {
      renderer?.unmount();
    });
  });

  it('enables bulk remove when entries are explicitly selected', () => {
    const removeSelectedMissingModels = vi.fn();
    const props = createBaseProps({
      missingModelsSelected: new Set(['entry:1']),
      removeSelectedMissingModels,
    });

    let renderer: ReactTestRenderer | null = null;
    act(() => {
      renderer = create(<ProviderModelsTab {...props} />);
    });

    const panel = renderer!.root.findByProps({ 'data-testid': 'drawer-missing-models-panel' });
    const buttons = panel.findAllByType('button');
    expect(buttons[1].props.disabled).toBe(false);

    act(() => {
      buttons[1].props.onClick();
    });
    expect(removeSelectedMissingModels).toHaveBeenCalledTimes(1);

    act(() => {
      renderer?.unmount();
    });
  });

  it('hides missing models panel when canRemoveMissingModels is false (upstream error, partial, or multi-credential)', () => {
    const props = createBaseProps({
      canRemoveMissingModels: false,
      modelDiscoveryError: 'Upstream 500',
    });

    let renderer: ReactTestRenderer | null = null;
    act(() => {
      renderer = create(<ProviderModelsTab {...props} />);
    });

    const panels = renderer!.root.findAllByProps({ 'data-testid': 'drawer-missing-models-panel' });
    expect(panels).toHaveLength(0);

    act(() => {
      renderer?.unmount();
    });
  });

  it('shows unverified-completeness notice only when modelDiscoveryCompleteness is unknown', () => {
    let unknownRenderer: ReactTestRenderer | null = null;
    act(() => {
      unknownRenderer = create(
        <ProviderModelsTab {...createBaseProps({ modelDiscoveryCompleteness: 'unknown' })} />
      );
    });
    expect(
      unknownRenderer!.root.findAllByProps({
        'data-testid': 'drawer-missing-models-unknown-notice',
      })
    ).toHaveLength(1);
    act(() => {
      unknownRenderer?.unmount();
    });

    let completeRenderer: ReactTestRenderer | null = null;
    act(() => {
      completeRenderer = create(
        <ProviderModelsTab {...createBaseProps({ modelDiscoveryCompleteness: 'complete' })} />
      );
    });
    expect(
      completeRenderer!.root.findAllByProps({
        'data-testid': 'drawer-missing-models-unknown-notice',
      })
    ).toHaveLength(0);
    act(() => {
      completeRenderer?.unmount();
    });
  });
});
