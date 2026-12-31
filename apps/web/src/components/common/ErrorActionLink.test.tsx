import { act, create, type ReactTestRenderer } from 'react-test-renderer';
import { describe, expect, it, vi } from 'vitest';
import { ErrorActionLink } from './ErrorActionLink';

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}));

const VALIDATION_URL = 'https://accounts.google.com/signin/continue?sarp=1&scc=1&plt=abc123';

describe('ErrorActionLink', () => {
  it('renders a safe external link and stops click/keyboard propagation', () => {
    const onParentClick = vi.fn();
    let renderer: ReactTestRenderer;
    act(() => {
      renderer = create(
        <div onClick={onParentClick}>
          <ErrorActionLink
            link={{ url: VALIDATION_URL, kind: 'validation' }}
            variant="inline"
            dataTestId="verify-link"
          />
        </div>
      );
    });

    const anchor = renderer!.root.findByProps({ 'data-testid': 'verify-link' });
    expect(anchor.type).toBe('a');
    expect(anchor.props.href).toBe(VALIDATION_URL);
    expect(anchor.props.target).toBe('_blank');
    expect(anchor.props.rel).toBe('noopener noreferrer');

    const stopPropagation = vi.fn();
    act(() => {
      anchor.props.onClick({ stopPropagation });
      anchor.props.onKeyDown({ key: 'Enter', stopPropagation });
    });
    expect(stopPropagation).toHaveBeenCalledTimes(2);
    expect(onParentClick).not.toHaveBeenCalled();
  });

  it('refuses to render an untrusted URL', () => {
    let renderer: ReactTestRenderer;
    act(() => {
      renderer = create(
        <ErrorActionLink
          link={{ url: 'https://accounts.google.com.evil.example/verify', kind: 'validation' }}
        />
      );
    });

    expect(renderer!.toJSON()).toBeNull();
  });
});
