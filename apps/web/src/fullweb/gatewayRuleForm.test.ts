import { createElement, type ReactNode } from 'react';
import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { describe, expect, it, vi } from 'vitest';
import { isRecord } from '../utils/helpers';
import { configurationText as c } from '../i18n/configurationWorkspace';
import { GatewayRuleEditor } from './GatewayRuleEditor';
import i18n from 'i18next';
import {
  formToRule,
  parseRuleText,
  ruleSummary,
  ruleToForm,
} from './gatewayRuleForm';
import {
  classifyFamilyReadState,
  describePayloadRule,
  describePayloadRuleDetail,
  diffPayloadRuleLists,
  matchPayloadFamilySearch,
  rulesEqual,
  sanitizeRulePath,
} from './gatewayPayloadRules';
import { gatewayFamilies } from './gatewayCatalog';
import { parseGatewayJSON, stringifyGatewayJSON } from './gatewayRuleJSON';

vi.mock('../components/ui/Modal', () => ({
  Modal: ({
    children,
    footer,
    open,
  }: {
    children: ReactNode;
    footer: ReactNode;
    open: boolean;
  }) => (open ? createElement('div', { role: 'dialog' }, children, footer) : null),
}));

const families = Object.fromEntries(gatewayFamilies().map((family) => [family.family, family]));

describe('gateway rule form', () => {
  it('round-trips a standard rule without losing a condition or a parameter', () => {
    const rule = {
      models: [
        {
          name: 'gpt-*',
          protocol: 'codex',
          'from-protocol': 'responses',
          headers: { 'X-Tier': 'gold' },
          match: [{ 'metadata.client': 'x' }, { 'metadata.n': 2 }],
          'not-match': [{ 'metadata.beta': true }],
          exist: ['metadata.tags'],
          'not-exist': ['tools'],
        },
      ],
      params: { 'reasoning.effort': 'high', temperature: 0.2 },
    };
    const form = ruleToForm(rule, families.default);
    const result = formToRule(form, families.default);
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    // The structured form is lossless for everything the CPAMP editor accepts.
    expect(result.rule).toEqual(rule);
  });

  it('keeps raw family values as JSON strings and rejects a non-JSON value', () => {
    const form = ruleToForm(
      { models: [{ name: 'gpt-*' }], params: { response_format: '{"type":"json_object"}' } },
      families['default-raw']
    );
    const result = formToRule(form, families['default-raw']);
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(isRecord(result.rule) && isRecord(result.rule.params)).toBe(true);
    if (isRecord(result.rule) && isRecord(result.rule.params)) {
      expect(result.rule.params.response_format).toBe('{"type":"json_object"}');
    }

    form.params[0].value = '{';
    const broken = formToRule(form, families['default-raw']);
    expect(broken.ok).toBe(false);
    if (!broken.ok) expect(broken.issue).toBe('rawValue');
  });

  it('rejects a duplicated rule path', () => {
    const filter = ruleToForm(
      { models: [{ name: '*' }], params: ['metadata.client'] },
      families.filter
    );
    filter.params.push({ path: 'metadata.client', type: 'string', value: '' });
    const duplicated = formToRule(filter, families.filter);
    expect(duplicated.ok).toBe(false);
    if (!duplicated.ok) expect(duplicated.issue).toBe('duplicateParam');

    const standard = ruleToForm({ models: [{ name: '*' }], params: {} }, families.default);
    standard.models[0].rows.push(
      { kind: 'exist', path: 'metadata.tags', type: 'string', value: '' },
      { kind: 'exist', path: 'metadata.tags', type: 'string', value: '' }
    );
    standard.params.push({ path: 'top_p', type: 'number', value: '1' });
    const duplicateCondition = formToRule(standard, families.default);
    expect(duplicateCondition.ok).toBe(false);
    if (!duplicateCondition.ok) expect(duplicateCondition.issue).toBe('duplicateCondition');
  });

  it('requires a model pattern and at least one parameter', () => {
    const form = ruleToForm({ models: [{ name: '*' }], params: {} }, families.default);
    form.models[0].name = '';
    const noName = formToRule(form, families.default);
    expect(noName.ok).toBe(false);
    if (!noName.ok) expect(noName.issue).toBe('modelName');

    form.models[0].name = '*';
    const noParams = formToRule(form, families.default);
    expect(noParams.ok).toBe(false);
    if (!noParams.ok) expect(noParams.issue).toBe('emptyParams');
  });

  it('validates advanced JSON without silently rewriting it and rejects unknown model keys', () => {
    const verbatim =
      '{"models":[{"name":"*","protocol":"codex","headers":{"X-Tier":"gold"}}],"params":{"a":"b"}}';
    const accepted = parseRuleText(verbatim, families.default);
    expect(accepted.ok).toBe(true);
    if (accepted.ok) expect(JSON.stringify(accepted.rule)).toBe(verbatim);

    for (const [family, body] of [
      ['default', '{"models":[{"name":"*","custom":1}],"params":{"a":"b"}}'],
      ['filter', '{"models":[{"name":"*","params":[]}],"params":["a"]}'],
      [
        'replace',
        '{"models":[{"name":"*","custom":1}],"target":{"role":"user","all":true},"replacements":[{"a":"b"}]}',
      ],
    ] as const) {
      expect(parseRuleText(body, families[family]), `${family} ${body}`).toEqual({
        ok: false,
        issue: 'jsonConditions',
      });
    }
    for (const [family, body] of [
      ['default', '{'],
      ['default', '{"models":[],"params":{}}'],
      ['default', '{"models":[{"name":""}],"params":{}}'],
      ['default', '{"models":[{"name":"*"}],"params":{},"extra":1}'],
      ['default', '{"models":[{"name":"*"}],"params":[]}'],
      ['filter', '{"models":[{"name":"*"}],"params":{}}'],
      ['default-raw', '{"models":[{"name":"*"}],"params":{"a":{"b":1}}}'],
    ] as const) {
      expect(parseRuleText(body, families[family]).ok, `${family} ${body}`).toBe(false);
    }
    for (const [family, body] of [
      ['default', '{"models":[{"name":" gpt-* "}],"params":{"a":1}}'],
      ['default', '{"models":[{"name":"*","headers":{"X-Foo":"1","x-foo":"2"}}],"params":{"a":1}}'],
      ['default', '{"models":[{"name":"*","headers":{" X-Foo ":"1"}}],"params":{"a":1}}'],
      ['default', '{"models":[{"name":"*","match":[{"a":1,"b":2}]}],"params":{"a":1}}'],
      ['default', '{"models":[{"name":"*","match":[{"a":1},{"a":2}]}],"params":{"a":1}}'],
      ['default', '{"models":[{"name":"*","not-match":[{" a ":1}]}],"params":{"a":1}}'],
      ['default', '{"models":[{"name":"*","exist":["a","a"]}],"params":{"a":1}}'],
      ['default', '{"models":[{"name":"*","not-exist":[" a "]}],"params":{"a":1}}'],
      ['default', '{"models":[{"name":"*"}],"params":{" a ":1}}'],
      ['filter', '{"models":[{"name":"*"}],"params":["a","a"]}'],
      ['filter', '{"models":[{"name":"*"}],"params":[" a "]}'],
      ['default-raw', '{"models":[{"name":"*"}],"params":{"a":"{bad"}}'],
    ] as const) {
      expect(parseRuleText(body, families[family]).ok, `${family} ${body}`).toBe(false);
    }

    const replaceRule = formToRule(
      {
        models: [{ name: 'gpt-*', protocol: '', from: '', rows: [] }],
        params: [],
        replaceTargetMode: 'all',
        replacePositions: '',
        replaceEntries: [{ search: '   ', replace: 'x' }],
      },
      families.replace
    );
    expect(replaceRule.ok).toBe(true);
  });

  it('summarizes a rule for the list without a translated value', () => {
    const summary = ruleSummary(
      { models: [{ name: 'gpt-*' }, { name: 'o3-*' }], params: { a: 1, b: 2 } },
      families.default
    );
    expect(summary).toContain('gpt-*, o3-*');
    expect(ruleSummary({ models: [{ name: '*' }], params: ['a'] }, families.filter)).toContain('*');
  });

  it('builds a valid payload.filter emptyRule for JSON mode save validation', async () => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    const onApply = vi.fn();
    let renderer: ReactTestRenderer | undefined;
    try {
      await act(async () => {
        renderer = create(
          createElement(GatewayRuleEditor, {
            family: families.filter,
            rules: [],
            readOnly: false,
            onCancel: vi.fn(),
            onApply,
          })
        );
      });
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-add' }).props.onClick();
      });
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-mode-json' }).props.onClick();
      });
      const jsonTextarea = renderer!.root.findByProps({ 'data-testid': 'rule-json' });
      expect(JSON.parse(jsonTextarea.props.value)).toEqual({
        models: [{ name: '*' }],
        params: [],
      });
      expect(parseRuleText(jsonTextarea.props.value, families.filter).ok).toBe(true);

      await act(async () => {
        jsonTextarea.props.onChange({
          target: { value: '{"models":[{"name":"*"}],"params":["metadata.client"]}' },
        });
      });
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-editor-apply' }).props.onClick();
      });
      expect(renderer!.root.findAllByProps({ 'data-testid': 'rule-error' })).toHaveLength(0);

      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-save' }).props.onClick();
      });
      expect(onApply).toHaveBeenCalledWith([
        { models: [{ name: '*' }], params: ['metadata.client'] },
      ]);
    } finally {
      if (renderer) {
        await act(async () => {
          renderer!.unmount();
        });
      }
    }
  });

  it('round-trips 64-bit wide integers losslessly in structured mode without failing object check', async () => {
    const wideRule = parseGatewayJSON(
      '{"models":[{"name":"*","match":[{"metadata.id":9007199254740993}]}],"params":{"requests.payload.limit":9007199254740993,"nested":{"id":-9007199254740995}}}'
    );
    const form = ruleToForm(wideRule, families.default);
    expect(form.models[0].rows[0]).toMatchObject({
      kind: 'match',
      path: 'metadata.id',
      type: 'number',
      value: '9007199254740993',
    });
    expect(form.params[0]).toMatchObject({
      path: 'requests.payload.limit',
      type: 'number',
      value: '9007199254740993',
    });

    const roundTripped = formToRule(form, families.default);
    expect(roundTripped.ok).toBe(true);
    if (roundTripped.ok) {
      const json = stringifyGatewayJSON(roundTripped.rule);
      expect(json).toContain('9007199254740993');
      expect(json).toContain('-9007199254740995');
      expect(json).not.toContain('9007199254740992');
    }

    // Bare wide-integer literal is still rejected when type is explicitly object.
    const badObject = formToRule(
      {
        ...form,
        params: [{ path: 'nested', type: 'object', value: '9007199254740993' }],
      },
      families.default
    );
    expect(badObject).toEqual({ ok: false, issue: 'paramValue', detail: 'nested' });

    // End-to-end through GatewayRuleEditor structured Apply -> Save.
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    const onApply = vi.fn();
    let renderer: ReactTestRenderer | undefined;
    try {
      await act(async () => {
        renderer = create(
          createElement(GatewayRuleEditor, {
            family: families.default,
            rules: [wideRule],
            readOnly: false,
            onCancel: vi.fn(),
            onApply,
          })
        );
      });
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-edit-0' }).props.onClick();
      });
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-editor-apply' }).props.onClick();
      });
      expect(renderer!.root.findAllByProps({ 'data-testid': 'rule-error' })).toHaveLength(0);
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-save' }).props.onClick();
      });
      expect(onApply).toHaveBeenCalledTimes(1);
      expect(stringifyGatewayJSON(onApply.mock.calls[0][0])).toContain('9007199254740993');
    } finally {
      if (renderer) {
        await act(async () => {
          renderer!.unmount();
        });
      }
    }
  });

  it('blocks switchMode("json") on invalid structured form without overwriting edits and lets empty replace round-trip', async () => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    let renderer: ReactTestRenderer | undefined;
    try {
      await act(async () => {
        renderer = create(
          createElement(GatewayRuleEditor, {
            family: families.default,
            rules: [{ models: [{ name: 'gpt-*' }], params: { temperature: 0.5 } }],
            readOnly: false,
            onCancel: vi.fn(),
            onApply: vi.fn(),
          })
        );
      });
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-edit-0' }).props.onClick();
      });
      await act(async () => {
        renderer!.root
          .findByProps({ 'data-testid': 'rule-model-name-0' })
          .props.onChange({ target: { value: '' } });
      });
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-mode-json' }).props.onClick();
      });
      expect(renderer!.root.findAllByProps({ 'data-testid': 'rule-json' })).toHaveLength(0);
      expect(renderer!.root.findByProps({ 'data-testid': 'rule-error' }).props.children).toBe(
        c('ruleIssueModelName')
      );
      expect(
        renderer!.root.findByProps({ 'data-testid': 'rule-model-name-0' }).props.value
      ).toBe('');
      await act(async () => {
        renderer!.unmount();
      });

      // Untouched Add rule on replace round-trips cleanly between structured and JSON without trapping.
      await act(async () => {
        renderer = create(
          createElement(GatewayRuleEditor, {
            family: families.replace,
            rules: [],
            readOnly: false,
            onCancel: vi.fn(),
            onApply: vi.fn(),
          })
        );
      });
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-add' }).props.onClick();
      });
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-mode-json' }).props.onClick();
      });
      expect(renderer!.root.findByProps({ 'data-testid': 'rule-json' })).toBeDefined();
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-mode-structured' }).props.onClick();
      });
      expect(renderer!.root.findByProps({ 'data-testid': 'rule-replace-search-0' })).toBeDefined();
      expect(renderer!.root.findAllByProps({ 'data-testid': 'rule-error' })).toHaveLength(0);
    } finally {
      if (renderer) {
        await act(async () => {
          renderer!.unmount();
        });
      }
    }
  });

  it('defaults param row value to "true" when switching param type to boolean', async () => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    const onApply = vi.fn();
    let renderer: ReactTestRenderer | undefined;
    try {
      await act(async () => {
        renderer = create(
          createElement(GatewayRuleEditor, {
            family: families.default,
            rules: [],
            readOnly: false,
            onCancel: vi.fn(),
            onApply,
          })
        );
      });
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-add' }).props.onClick();
      });
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-param-add' }).props.onClick();
      });
      const findParamRow = () =>
        renderer!.root.find(
          (node) => typeof node.type === 'string' && node.props['data-param-row'] === 0
        );
      await act(async () => {
        findParamRow().findAllByType('input')[0].props.onChange({ target: { value: 'stream' } });
      });
      await act(async () => {
        findParamRow().findByType('select').props.onChange({ target: { value: 'boolean' } });
      });
      expect(findParamRow().findAllByType('input')[1].props.value).toBe('true');

      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-editor-apply' }).props.onClick();
      });
      await act(async () => {
        renderer!.root.findByProps({ 'data-testid': 'rule-save' }).props.onClick();
      });
      expect(onApply).toHaveBeenCalledWith([{ models: [{ name: '*' }], params: { stream: true } }]);
    } finally {
      if (renderer) {
        await act(async () => {
          renderer!.unmount();
        });
      }
    }
  });

  it('flags replace rows with empty search and non-empty replacement instead of silently dropping', () => {
    const result = formToRule(
      {
        models: [{ name: '*', protocol: '', from: '', rows: [] }],
        params: [],
        replaceTargetMode: 'all',
        replacePositions: '',
        replaceEntries: [
          { search: 'foo', replace: 'bar' },
          { search: '', replace: 'non-empty' },
        ],
      },
      families.replace
    );
    expect(result).toEqual({ ok: false, issue: 'replacePairs' });
  });

  it('reproduces #1631: shows model protocol and configured parameter path/value in override summary', () => {
    const issue1631Rule = {
      models: [{ name: '*', protocol: 'openai' }],
      params: { 'messages.#(role=="developer")#.role': 'system' },
    };
    const summary = ruleSummary(issue1631Rule, families.override);
    expect(summary).toContain('*');
    expect(summary).toContain('openai');
    expect(summary).toContain('messages.#(role=="developer")#.role');
    expect(summary).toContain('"system"');
  });

  it('preserves JSON types and wide integers in ruleSummary while distinguishing zero/false/null/empty/string', () => {
    const typedRule = parseGatewayJSON(
      '{"models":[{"name":"*"}],"params":{"n0":0,"s0":"0","b0":false}}'
    );
    const s1 = ruleSummary(typedRule, families.override);
    expect(s1).toContain('n0 → 0');
    expect(s1).toContain('s0 → "0"');
    expect(s1).toContain('b0 → false');

    const wideRule = parseGatewayJSON(
      '{"models":[{"name":"*"}],"params":{"bf":"false","nil":null,"empty":""}}'
    );
    const s2 = ruleSummary(wideRule, families.default);
    expect(s2).toContain('bf → "false"');
    expect(s2).toContain('nil → null');
    expect(s2).toContain('empty → ""');

    const int64Rule = parseGatewayJSON(
      '{"models":[{"name":"*"}],"params":{"big":9007199254740993,"arr":[],"obj":{}}}'
    );
    const s3 = ruleSummary(int64Rule, families.override);
    expect(s3).toContain('9007199254740993');
    expect(s3).not.toContain('__cpamp_wide_integer__');
    expect(s3).toContain('arr → []');
    expect(s3).toContain('obj → {}');
  });

  it('marks RAW families, lists filter paths, previews replace rules, and masks only real credentials', () => {
    const rawRule = {
      models: [{ name: 'gpt-*', protocol: 'responses', 'from-protocol': 'openai' }],
      params: { response_format: '{"type":  "json_object"}' },
    };
    const rawSummary = ruleSummary(rawRule, families['override-raw']);
    expect(rawSummary).toContain('RAW');
    expect(rawSummary).toContain('openai');
    expect(rawSummary).toContain('responses');
    expect(rawSummary).toContain('response_format');

    const filterSummary = ruleSummary(
      { models: [{ name: '*' }], params: ['metadata.trace', 'tools'] },
      families.filter
    );
    expect(filterSummary).toContain('metadata.trace');
    expect(filterSummary).toContain('tools');

    const replaceSummary = ruleSummary(
      {
        models: [{ name: '*' }],
        target: { role: 'user', positions: [1, 2] },
        replacements: [{ 'old phrase': 'new phrase' }],
      },
      families.replace
    );
    expect(replaceSummary).toContain('#1, 2');
    expect(replaceSummary).toContain('"old phrase" → "new phrase"');

    const businessAndSecretRule = {
      models: [
        {
          name: '*',
          headers: { Authorization: 'Bearer sk-secret-token-12345678', 'X-Client-Tier': 'gold' },
        },
      ],
      params: {
        max_tokens: 4096,
        temperature: 0.7,
        api_key: 'sk-live-secret987654321',
      },
    };
    const secSummary = ruleSummary(businessAndSecretRule, families.override);
    expect(secSummary).toContain('max_tokens → 4096');
    expect(secSummary).toContain('temperature → 0.7');
    expect(secSummary).not.toContain('sk-secret-token-12345678');
    expect(secSummary).not.toContain('sk-live-secret987654321');
  });

  it('distinguishes multiple wildcard rules with same param count by protocol, condition, path, and value without mutating inputs', () => {
    const ruleA = {
      models: [{ name: '*', protocol: 'openai', headers: { 'X-Client-Tier': 'gold' } }],
      params: { temperature: 0.2 },
    };
    const ruleB = {
      models: [{ name: '*', protocol: 'claude', exist: ['tools'] }],
      params: { temperature: 0.9 },
    };
    const snapshotA = stringifyGatewayJSON(ruleA);
    const snapshotB = stringifyGatewayJSON(ruleB);

    const sumA = ruleSummary(ruleA, families.override);
    const sumB = ruleSummary(ruleB, families.override);
    expect(sumA).not.toBe(sumB);
    expect(sumA).toContain('openai');
    expect(sumA).toContain('X-Client-Tier');
    expect(sumA).toContain('0.2');
    expect(sumB).toContain('claude');
    expect(sumB).toContain('tools');
    expect(sumB).toContain('0.9');

    // Original objects remain completely untouched.
    expect(stringifyGatewayJSON(ruleA)).toBe(snapshotA);
    expect(stringifyGatewayJSON(ruleB)).toBe(snapshotB);
  });

  it('limits preview work before formatting hidden params and handles complex objects lazily', () => {
    const params: Record<string, unknown> = {
      a: 1,
      b: { nested: { deep: [1, 2, 3] } },
      c: [10, 20],
    };
    let hiddenAccessed = false;
    Object.defineProperty(params, 'hidden_fourth', {
      enumerable: true,
      get() {
        hiddenAccessed = true;
        return { huge: 'payload' };
      },
    });
    const rule = { models: [{ name: '*' }], params };
    const pres = describePayloadRule(rule, families.override);
    expect(pres.previewItems).toHaveLength(3);
    expect(pres.hiddenOperationCount).toBe(1);
    expect(pres.hasMoreDetail).toBe(true);
    expect(hiddenAccessed).toBe(false);

    // Expanding on demand reads and formats the hidden item and nested object.
    const detail = describePayloadRuleDetail(rule, families.override);
    expect(hiddenAccessed).toBe(true);
    expect(detail.items).toHaveLength(4);
    expect(detail.items[1].value).toContain('"deep"');
    expect(detail.items[3].path).toBe('hidden_fourth');
  });

  it('preserves RAW verbatim quotes/whitespace in detail and distinguishes replace empty vs missing', () => {
    const rawDoc = '{\n  "type":   "json_object",\n  "strict": true\n}';
    const rawRule = { models: [{ name: '*' }], params: { response_format: rawDoc } };
    const pres = describePayloadRule(rawRule, families['default-raw']);
    expect(pres.isRaw).toBe(true);
    expect(pres.previewItems[0].value).not.toContain('\n');
    const rawDetail = describePayloadRuleDetail(rawRule, families['default-raw']);
    expect(rawDetail.items[0].value).toBe(rawDoc);

    const replaceRule = {
      models: [{ name: '*' }],
      target: { role: 'user', all: true },
      replacements: [
        { short: '' },
        { missingKey: null as unknown as string },
        { ['long '.repeat(20)]: 'replacement '.repeat(20) },
      ],
    };
    const repDetail = describePayloadRuleDetail(replaceRule, families.replace);
    expect(repDetail.items[0].replaceEmpty).toBe(true);
    expect(repDetail.items[0].replaceMissing).toBe(false);
    expect(repDetail.items[1].replaceMissing).toBe(true);
    expect(repDetail.items[1].replaceEmpty).toBe(false);
  });

  it('masks sensitive path literals, auth headers, and credential shapes without hiding normal LLM params', () => {
    const safeNormal = sanitizeRulePath('messages.#(role=="developer")#.role');
    expect(safeNormal).toEqual({ text: 'messages.#(role=="developer")#.role', masked: false });

    const sensitivePath = sanitizeRulePath('headers.#(Authorization=="Bearer secret-xyz-123")#.value');
    expect(sensitivePath.masked).toBe(true);
    expect(sensitivePath.text).not.toContain('secret-xyz-123');

    const rule = {
      models: [
        {
          name: '*',
          headers: {
            Authorization: 'Bearer sk-proj-1234567890abcdef',
            'X-Api-Key': 'raw-key-value',
            'X-Client-Tier': 'enterprise',
          },
        },
      ],
      params: {
        max_tokens: 8192,
        max_completion_tokens: 4096,
        'reasoning.effort': 'high',
        service_tier: 'priority',
        temperature: 0,
        'auth.access_token': 'eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijk12345',
        proxy_url_override: 'https://alice:hunter2@proxy.internal:8080',
      },
    };
    const detail = describePayloadRuleDetail(rule, families.override);
    const serialized = JSON.stringify(detail);
    expect(serialized).toContain('8192');
    expect(serialized).toContain('4096');
    expect(serialized).toContain('high');
    expect(serialized).toContain('priority');
    expect(serialized).toContain('enterprise');
    expect(serialized).not.toContain('sk-proj-1234567890abcdef');
    expect(serialized).not.toContain('raw-key-value');
    expect(serialized).not.toContain('eyJhbGciOiJIUzI1NiJ9');
    expect(serialized).not.toContain('hunter2');
  });

  it('compares rules semantically (key-order insensitive, array/RAW order sensitive) and handles duplicates and protected-only diffs', () => {
    const r1 = [{ models: [{ name: '*' }], params: { a: 1, b: 2 } }];
    const r1ReorderedKeys = [{ models: [{ name: '*' }], params: { b: 2, a: 1 } }];
    expect(rulesEqual(r1, r1ReorderedKeys)).toBe(true);

    // RAW string whitespace difference is meaningful.
    const rawA = [{ models: [{ name: '*' }], params: { x: '{"a":1}' } }];
    const rawB = [{ models: [{ name: '*' }], params: { x: '{"a": 1}' } }];
    expect(rulesEqual(rawA, rawB)).toBe(false);

    // Rule reorder is detected cleanly when rules are distinct.
    const ruleOne = { models: [{ name: '*' }], params: { a: 1 } };
    const ruleTwo = { models: [{ name: '*' }], params: { b: 2 } };
    const movedDiff = diffPayloadRuleLists([ruleOne, ruleTwo], [ruleTwo, ruleOne], families.override);
    expect(movedDiff.changed).toBe(true);
    expect(movedDiff.mode).toBe('paired');
    expect(movedDiff.entries.every((entry) => entry.kind === 'moved')).toBe(true);

    // Duplicate rules fall back to indexed side-by-side without fabricating identity.
    const dupDiff = diffPayloadRuleLists([ruleOne, ruleOne], [ruleOne, ruleTwo], families.override);
    expect(dupDiff.changed).toBe(true);
    expect(dupDiff.mode).toBe('side-by-side');

    // Deleting the last rule reports cleared + removed entry.
    const clearedDiff = diffPayloadRuleLists([ruleOne], [], families.override);
    expect(clearedDiff.cleared).toBe(true);
    expect(clearedDiff.entries).toHaveLength(1);
    expect(clearedDiff.entries[0].kind).toBe('removed');

    // Protected-content-only change is flagged without exposing plaintext.
    const secBefore = [{ models: [{ name: '*', headers: { Authorization: 'Bearer sk-old-11111111' } }], params: { temperature: 0 } }];
    const secAfter = [{ models: [{ name: '*', headers: { Authorization: 'Bearer sk-new-22222222' } }], params: { temperature: 0 } }];
    const secDiff = diffPayloadRuleLists(secBefore, secAfter, families.override);
    expect(secDiff.changed).toBe(true);
    expect(secDiff.protectedContentChanged).toBe(true);
    expect(secDiff.entries[0].protectedContentChanged).toBe(true);
  });

  it('classifies readability states accurately and supports all 4 supported locales without broken keys', async () => {
    expect(classifyFamilyReadState({ mode: 'unavailable', readable: false, writable: false, rulesWritable: false }, undefined)).toBe('unreadable');
    expect(
      classifyFamilyReadState(
        { mode: 'external', readable: true, writable: true, rulesWritable: false },
        { family: 'override', path: 'requests.payload.override', rules: null, baseline: '', writable: false, readOnly: true }
      )
    ).toBe('unavailable');
    expect(
      classifyFamilyReadState(
        { mode: 'external', readable: true, writable: true, rulesWritable: false },
        { family: 'override', path: 'requests.payload.override', rules: null, baseline: 'a'.repeat(64), writable: false, readOnly: true }
      )
    ).toBe('unset');
    expect(
      classifyFamilyReadState(
        { mode: 'external', readable: true, writable: true, rulesWritable: false },
        { family: 'override', path: 'requests.payload.override', rules: [], baseline: 'a'.repeat(64), writable: false, readOnly: true }
      )
    ).toBe('ready');

    // Search excludes replace bodies and sensitive path literals.
    const replaceSearch = matchPayloadFamilySearch(
      families.replace,
      [{ models: [{ name: 'gpt-4' }], target: { role: 'user', all: true }, replacements: [{ secret_body: 'new_body' }] }],
      'secret_body',
      true
    );
    expect(replaceSearch.matched).toBe(false);

    const pathLiteralSearch = matchPayloadFamilySearch(
      families.override,
      [{ models: [{ name: '*' }], params: { 'headers.#(Authorization=="Bearer mytoken999")#.x': 1 } }],
      'mytoken999',
      true
    );
    expect(pathLiteralSearch.matched).toBe(false);

    const prevLang = i18n.resolvedLanguage;
    try {
      for (const lang of ['en', 'zh-CN', 'zh-TW', 'ru'] as const) {
        Object.defineProperty(i18n, 'resolvedLanguage', { value: lang, configurable: true });
        const pres = describePayloadRule(
          { models: [{ name: '*', protocol: 'openai' }], params: { temperature: 0.5 } },
          families.override
        );
        expect(pres.actionLabel.length).toBeGreaterThan(0);
      }
    } finally {
      Object.defineProperty(i18n, 'resolvedLanguage', { value: prevLang, configurable: true });
    }
  });

  it('allows expanding rule details in GatewayRuleEditor readOnly mode with zero write controls', async () => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    let renderer: ReactTestRenderer | undefined;
    try {
      await act(async () => {
        renderer = create(
          createElement(GatewayRuleEditor, {
            family: families.override,
            rules: [
              {
                models: [{ name: '*', protocol: 'openai' }],
                params: { a: 1, b: 2, c: 3, service_tier: 'priority' },
              },
            ],
            readOnly: true,
            onCancel: vi.fn(),
            onApply: vi.fn(),
          })
        );
      });
      expect(renderer!.root.findAllByProps({ 'data-testid': 'rule-save' })).toHaveLength(0);
      expect(renderer!.root.findAllByProps({ 'data-testid': 'rule-add' })).toHaveLength(0);
      expect(renderer!.root.findAllByProps({ 'data-testid': 'rule-edit-0' })).toHaveLength(0);

      const toggle = renderer!.root.findByProps({ 'data-testid': 'rule-editor-rule-0-toggle' });
      await act(async () => toggle.props.onClick());
      const detail = renderer!.root.findByProps({ 'data-testid': 'rule-editor-rule-0-detail' });
      const text = detail
        .findAll((node) => typeof node.type === 'string')
        .map((node) => [node.props.children].flat(3).filter((item) => typeof item === 'string').join(''))
        .join(' ');
      expect(text).toContain('service_tier');
      expect(text).toContain('"priority"');
    } finally {
      if (renderer) {
        await act(async () => renderer!.unmount());
      }
    }
  });

  it('redacts unquoted gjson credential literals, unanchored Bearer values, and camelCase secret keys while keeping normal params visible', () => {
    const unquoted = sanitizeRulePath('entries.#(access_token==123456)#.enabled');
    expect(unquoted.masked).toBe(true);
    expect(unquoted.text).not.toContain('123456');

    const unquotedSearch = matchPayloadFamilySearch(
      families.override,
      [{ models: [{ name: '*' }], params: { 'entries.#(access_token==123456)#.enabled': true } }],
      '123456',
      true
    );
    expect(unquotedSearch.matched).toBe(false);

    const rule = {
      models: [{ name: '*' }],
      params: {
        note: 'Upstream auth was Bearer opaque-example',
        'headers.Authorization.0': 'opaque-local-header-val',
        'credentials.login': 'opaque-login-val',
        'headers.X-Client-Tier': 'gold-tier',
        nested: { clientSecret: 's3cr3t-value', maxTokens: 2048 },
        max_tokens: 4096,
      },
    };
    const pres = describePayloadRule(rule, families.override);
    const presJson = JSON.stringify(pres);
    expect(presJson).not.toContain('opaque-example');
    expect(presJson).not.toContain('opaque-local-header-val');
    expect(presJson).not.toContain('opaque-login-val');
    const detail = describePayloadRuleDetail(rule, families.override);
    const json = JSON.stringify(detail);
    expect(json).not.toContain('opaque-example');
    expect(json).not.toContain('opaque-local-header-val');
    expect(json).not.toContain('opaque-login-val');
    expect(json).not.toContain('s3cr3t-value');
    expect(json).toContain('gold-tier');
    expect(json).toContain('2048');
    expect(json).toContain('4096');
  });

  it('renders CPA replace target paths/roles, bounded positions, regex entries, escaped 80-char cap, and conservative diff pairing', () => {
    const pathReplaceRule = {
      models: [{ name: '*' }],
      target: { paths: ['metadata.note'] },
      replacements: [{ pattern: 'a+', replacement: '' }],
    };
    const pathPres = describePayloadRule(pathReplaceRule, families.replace);
    expect(pathPres.replaceScope).toBe('paths: metadata.note');
    expect(pathPres.totalOperationCount).toBe(1);
    expect(pathPres.previewItems[0].replaceSearch).toBe('/a+/');
    expect(pathPres.previewItems[0].replaceEmpty).toBe(true);

    const sysReplaceRule = {
      models: [{ name: '*' }],
      target: { role: 'system', all: true },
      replacements: [{ foo: 'bar' }],
    };
    expect(describePayloadRule(sysReplaceRule, families.replace).replaceScope).toBe('system (all)');

    const manyPositionsRule = {
      models: [{ name: '*' }],
      target: { role: 'user', positions: [1, 2, 3, 4, 5, 6, 7, 8] },
      replacements: [{ foo: 'bar' }],
    };
    expect(describePayloadRule(manyPositionsRule, families.replace).replaceScope).toBe('#1, 2, 3, +5');
    expect(describePayloadRuleDetail(manyPositionsRule, families.replace).replaceScope).toBe(
      '#1, 2, 3, 4, 5, 6, 7, 8'
    );

    // 50 backslashes expand to 102 chars when JSON-escaped; preview must stay <= 80 chars.
    const slashRule = { models: [{ name: '*' }], params: { p: '\\'.repeat(50) } };
    const slashPres = describePayloadRule(slashRule, families.override);
    expect((slashPres.previewItems[0].value ?? '').length).toBeLessThanOrEqual(80);

    // Replacing two unrelated rules [A,B] -> [C,D] uses side-by-side fallback.
    const a = { models: [{ name: 'a' }], params: { x: 1 } };
    const b = { models: [{ name: 'b' }], params: { x: 2 } };
    const cRule = { models: [{ name: 'c' }], params: { y: 3 } };
    const dRule = { models: [{ name: 'd' }], params: { y: 4 } };
    expect(diffPayloadRuleLists([a, b], [cRule, dRule], families.override).mode).toBe('side-by-side');

    // Protected-only diff is unaffected by >16KB truncation or object key order.
    const longPrefix = 'x'.repeat(17_000);
    const rawDiff = diffPayloadRuleLists(
      [{ models: [{ name: '*' }], params: { body: `${longPrefix}A` } }],
      [{ models: [{ name: '*' }], params: { body: `${longPrefix}B` } }],
      families['default-raw']
    );
    expect(rawDiff.protectedContentChanged).toBe(false);

    const reorderedProtectedDiff = diffPayloadRuleLists(
      [
        {
          models: [{ name: '*', headers: { Authorization: 'Bearer sk-old-11111111' } }],
          params: { a: 1, b: 2 },
        },
      ],
      [
        {
          models: [{ name: '*', headers: { Authorization: 'Bearer sk-new-22222222' } }],
          params: { b: 2, a: 1 },
        },
      ],
      families.override
    );
    expect(reorderedProtectedDiff.protectedContentChanged).toBe(true);

    // Transient config_read_unavailable classifies as unavailable, not unreadable.
    expect(
      classifyFamilyReadState(
        { mode: 'managed', readable: false, writable: false, rulesWritable: false, reason: 'config_read_unavailable' },
        undefined
      )
    ).toBe('unavailable');
  });

  it('never leaks credentials in oversized RAW previews or escaped JSON keys, and never flags non-secret condition reorders as protected changes', () => {
    const oversizedRaw = JSON.stringify({
      credentials: { login: 'opaque-private-secret' },
      padding: 'a'.repeat(5000),
    });
    const oversizedRule = { models: [{ name: '*' }], params: { body: oversizedRaw } };
    const pres = describePayloadRule(oversizedRule, families['default-raw']);
    expect(pres.previewItems[0].value).not.toContain('opaque-private-secret');
    expect(pres.previewItems[0].complex).toBe(true);
    const detail = describePayloadRuleDetail(oversizedRule, families['default-raw']);
    expect(detail.items[0].value).not.toContain('opaque-private-secret');

    const escapedKeyRaw = '{"\\u0070assword":"escaped-secret-val","temperature":0.5}';
    const escapedRule = { models: [{ name: '*' }], params: { body: escapedKeyRaw } };
    expect(describePayloadRule(escapedRule, families['default-raw']).previewItems[0].value).not.toContain(
      'escaped-secret-val'
    );
    expect(describePayloadRuleDetail(escapedRule, families['default-raw']).items[0].value).not.toContain(
      'escaped-secret-val'
    );

    // Reordering two ordinary match conditions must NOT be labeled Protected content changed.
    const condA = [{ models: [{ name: '*', match: [{ a: '1' }, { b: '2' }] }], params: { temperature: 0 } }];
    const condB = [{ models: [{ name: '*', match: [{ b: '2' }, { a: '1' }] }], params: { temperature: 0 } }];
    const condDiff = diffPayloadRuleLists(condA, condB, families.override);
    expect(condDiff.changed).toBe(true);
    expect(condDiff.protectedContentChanged).toBe(false);
    expect(condDiff.entries[0]?.protectedContentChanged).toBe(false);
  });
});
