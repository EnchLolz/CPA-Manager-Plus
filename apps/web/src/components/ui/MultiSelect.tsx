import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
} from 'react';
import { createPortal } from 'react-dom';
import { useIsRouteActive } from '@/router/routeActivity';
import { IconCheck, IconChevronDown, IconX } from './icons';
import { isImeComposingKeyEvent } from './imeGuard';
import styles from './MultiSelect.module.scss';

export interface MultiSelectOption {
  value: string;
  label: string;
}

export interface MultiSelectProps {
  values: readonly string[];
  options: ReadonlyArray<MultiSelectOption>;
  onChange: (values: string[]) => void;
  allLabel: string;
  clearLabel?: string;
  className?: string;
  triggerClassName?: string;
  dropdownClassName?: string;
  disabled?: boolean;
  ariaLabel?: string;
  fullWidth?: boolean;
  id?: string;
  size?: 'sm' | 'md';
}

const VIEWPORT_MARGIN = 8;
const DROPDOWN_OFFSET = 6;
const DROPDOWN_MAX_HEIGHT = 260;
const DROPDOWN_MIN_HEIGHT = 96;
const DROPDOWN_Z_INDEX = 2010;
const SELECT_OPEN_EVENT = 'cpamp-select-open';

const resolveDropdownStyle = (element: HTMLElement): CSSProperties => {
  const rect = element.getBoundingClientRect();
  const viewportWidth = window.innerWidth;
  const viewportHeight = window.innerHeight;
  const maxAvailableWidth = Math.max(0, viewportWidth - VIEWPORT_MARGIN * 2);
  const minWidth = Math.min(rect.width, maxAvailableWidth);
  const maxLeft = Math.max(VIEWPORT_MARGIN, viewportWidth - minWidth - VIEWPORT_MARGIN);
  const left = Math.min(Math.max(rect.left, VIEWPORT_MARGIN), maxLeft);
  const maxWidth = Math.max(minWidth, viewportWidth - left - VIEWPORT_MARGIN);
  const spaceBelow = viewportHeight - rect.bottom - VIEWPORT_MARGIN - DROPDOWN_OFFSET;
  const spaceAbove = rect.top - VIEWPORT_MARGIN - DROPDOWN_OFFSET;
  const direction = spaceBelow >= DROPDOWN_MAX_HEIGHT || spaceBelow >= spaceAbove ? 'down' : 'up';
  const availableHeight = direction === 'down' ? spaceBelow : spaceAbove;
  const maxHeight = Math.max(DROPDOWN_MIN_HEIGHT, Math.min(DROPDOWN_MAX_HEIGHT, availableHeight));

  return direction === 'down'
    ? {
        position: 'fixed',
        top: rect.bottom + DROPDOWN_OFFSET,
        left,
        minWidth,
        width: 'max-content',
        maxWidth,
        maxHeight,
        zIndex: DROPDOWN_Z_INDEX,
      }
    : {
        position: 'fixed',
        bottom: viewportHeight - rect.top + DROPDOWN_OFFSET,
        left,
        minWidth,
        width: 'max-content',
        maxWidth,
        maxHeight,
        zIndex: DROPDOWN_Z_INDEX,
      };
};

export function MultiSelect({
  values,
  options,
  onChange,
  allLabel,
  clearLabel,
  className,
  triggerClassName,
  dropdownClassName,
  disabled = false,
  ariaLabel,
  fullWidth = true,
  id,
  size = 'md',
}: MultiSelectProps) {
  const isRouteActive = useIsRouteActive();
  const generatedId = useId();
  const selectId = id ?? generatedId;
  const listboxId = `${selectId}-listbox`;
  const [open, setOpen] = useState(false);
  if ((disabled || !isRouteActive) && open) {
    setOpen(false);
  }
  const [highlightedIndex, setHighlightedIndex] = useState(-1);
  const wrapRef = useRef<HTMLDivElement | null>(null);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const dropdownRef = useRef<HTMLDivElement | null>(null);
  const [dropdownStyle, setDropdownStyle] = useState<CSSProperties | null>(null);
  const isOpen = open && !disabled && isRouteActive;
  const selectedSet = useMemo(() => new Set(values), [values]);
  const selectedLabels = useMemo(() => {
    const labelByValue = new Map(options.map((option) => [option.value, option.label]));
    return values.map((value) => labelByValue.get(value) ?? value);
  }, [options, values]);

  const summaryText = selectedLabels.length === 0 ? allLabel : selectedLabels.join(', ');
  // Index 0 is the "All" option; indices 1..options.length map to options[index - 1].
  const totalItemCount = options.length + 1;
  const resolvedHighlightedIndex =
    highlightedIndex >= 0 && highlightedIndex < totalItemCount ? highlightedIndex : 0;

  const focusTrigger = useCallback(() => {
    triggerRef.current?.focus();
  }, []);

  const openDropdown = useCallback(
    (initialIndex?: number) => {
      if (disabled || !isRouteActive) return;
      if (typeof document !== 'undefined') {
        document.dispatchEvent(new CustomEvent(SELECT_OPEN_EVENT, { detail: selectId }));
      }
      const firstSelectedOptionIndex = options.findIndex((opt) => selectedSet.has(opt.value));
      const fallbackIndex = firstSelectedOptionIndex >= 0 ? firstSelectedOptionIndex + 1 : 0;
      setHighlightedIndex(initialIndex ?? fallbackIndex);
      setOpen(true);
      focusTrigger();
    },
    [disabled, focusTrigger, isRouteActive, options, selectId, selectedSet]
  );

  const closeDropdown = useCallback(
    (restoreFocus = false) => {
      setOpen(false);
      if (restoreFocus) {
        focusTrigger();
      }
    },
    [focusTrigger]
  );

  const updatePosition = useCallback(() => {
    if (!wrapRef.current || typeof window === 'undefined') return;
    setDropdownStyle(resolveDropdownStyle(wrapRef.current));
  }, []);

  useLayoutEffect(() => {
    if (!isOpen) return;
    updatePosition();
  }, [isOpen, updatePosition, options.length]);

  useEffect(() => {
    if (!isOpen || typeof document === 'undefined' || typeof window === 'undefined') return;

    const handlePointerDown = (event: MouseEvent) => {
      const target = event.target as Node | null;
      if (wrapRef.current?.contains(target) || dropdownRef.current?.contains(target)) return;
      setOpen(false);
    };

    const handleFocusIn = (event: FocusEvent) => {
      const target = event.target as Node | null;
      if (wrapRef.current?.contains(target) || dropdownRef.current?.contains(target)) return;
      setOpen(false);
    };

    const handleDocumentKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        if (event.defaultPrevented || isImeComposingKeyEvent(event)) return;
        event.preventDefault();
        event.stopPropagation();
        closeDropdown(true);
      }
    };

    const handleOtherSelectOpen = (event: Event) => {
      const customEvent = event as CustomEvent<string>;
      if (customEvent.detail !== selectId) {
        setOpen(false);
      }
    };

    document.addEventListener('mousedown', handlePointerDown);
    document.addEventListener('focusin', handleFocusIn);
    document.addEventListener('keydown', handleDocumentKeyDown, true);
    document.addEventListener(SELECT_OPEN_EVENT, handleOtherSelectOpen);
    window.addEventListener('resize', updatePosition);
    window.addEventListener('scroll', updatePosition, true);

    return () => {
      document.removeEventListener('mousedown', handlePointerDown);
      document.removeEventListener('focusin', handleFocusIn);
      document.removeEventListener('keydown', handleDocumentKeyDown, true);
      document.removeEventListener(SELECT_OPEN_EVENT, handleOtherSelectOpen);
      window.removeEventListener('resize', updatePosition);
      window.removeEventListener('scroll', updatePosition, true);
    };
  }, [closeDropdown, isOpen, selectId, updatePosition]);

  useEffect(() => {
    if (!isOpen || typeof document === 'undefined') return;
    const highlightedEl = document.getElementById(
      `${selectId}-option-${resolvedHighlightedIndex}`
    );
    highlightedEl?.scrollIntoView?.({ block: 'nearest' });
  }, [isOpen, resolvedHighlightedIndex, selectId]);

  const toggleOption = useCallback(
    (optionValue: string) => {
      if (selectedSet.has(optionValue)) {
        onChange(values.filter((item) => item !== optionValue));
      } else {
        onChange([...values, optionValue]);
      }
    },
    [onChange, selectedSet, values]
  );

  const selectAll = useCallback(() => {
    onChange([]);
    closeDropdown(true);
  }, [closeDropdown, onChange]);

  const handleOptionMouseDown = useCallback((event: ReactMouseEvent<HTMLDivElement>) => {
    // Keep DOM focus anchored on the combobox trigger across portal pointer interactions.
    event.preventDefault();
  }, []);

  const handleOptionClick = useCallback(
    (optionValue: string, itemIndex: number) => {
      setHighlightedIndex(itemIndex);
      toggleOption(optionValue);
      focusTrigger();
    },
    [focusTrigger, toggleOption]
  );

  const handleClear = (event: ReactMouseEvent<HTMLButtonElement>) => {
    event.stopPropagation();
    onChange([]);
    closeDropdown(true);
  };

  const moveHighlight = useCallback(
    (direction: 1 | -1) => {
      if (totalItemCount === 0) return;
      setHighlightedIndex((resolvedHighlightedIndex + direction + totalItemCount) % totalItemCount);
    },
    [resolvedHighlightedIndex, totalItemCount]
  );

  const handleKeyDown = useCallback(
    (event: ReactKeyboardEvent<HTMLElement>) => {
      if (disabled) return;

      switch (event.key) {
        case 'ArrowDown':
          event.preventDefault();
          if (!isOpen) {
            openDropdown();
            return;
          }
          moveHighlight(1);
          return;
        case 'ArrowUp':
          event.preventDefault();
          if (!isOpen) {
            openDropdown(totalItemCount - 1);
            return;
          }
          moveHighlight(-1);
          return;
        case 'Home':
          if (!isOpen) return;
          event.preventDefault();
          setHighlightedIndex(0);
          return;
        case 'End':
          if (!isOpen) return;
          event.preventDefault();
          setHighlightedIndex(totalItemCount - 1);
          return;
        case 'Enter':
        case ' ': {
          event.preventDefault();
          if (!isOpen) {
            openDropdown();
            return;
          }
          if (resolvedHighlightedIndex === 0) {
            selectAll();
          } else {
            const option = options[resolvedHighlightedIndex - 1];
            if (option) toggleOption(option.value);
          }
          return;
        }
        case 'Escape':
          if (!isOpen) return;
          event.preventDefault();
          event.stopPropagation();
          closeDropdown(true);
          return;
        case 'Tab':
          if (isOpen) setOpen(false);
          return;
        default:
          return;
      }
    },
    [
      closeDropdown,
      disabled,
      isOpen,
      moveHighlight,
      openDropdown,
      options,
      resolvedHighlightedIndex,
      selectAll,
      toggleOption,
      totalItemCount,
    ]
  );

  const activeDescendantId = isOpen ? `${selectId}-option-${resolvedHighlightedIndex}` : undefined;

  const dropdownNode = isOpen ? (
    <div
      ref={dropdownRef}
      id={listboxId}
      role="listbox"
      aria-multiselectable="true"
      aria-label={ariaLabel}
      className={[styles.dropdown, dropdownClassName].filter(Boolean).join(' ')}
      style={dropdownStyle ?? undefined}
      onKeyDown={handleKeyDown}
    >
      <div
        id={`${selectId}-option-0`}
        role="option"
        aria-selected={values.length === 0}
        className={[
          styles.option,
          values.length === 0 ? styles.optionActive : '',
          resolvedHighlightedIndex === 0 ? styles.optionHighlighted : '',
        ]
          .filter(Boolean)
          .join(' ')}
        onMouseDown={handleOptionMouseDown}
        onMouseEnter={() => setHighlightedIndex(0)}
        onClick={() => {
          setHighlightedIndex(0);
          selectAll();
        }}
      >
        <span
          className={[styles.checkbox, values.length === 0 ? styles.checkboxChecked : '']
            .filter(Boolean)
            .join(' ')}
          aria-hidden="true"
        >
          {values.length === 0 ? <IconCheck size={12} /> : null}
        </span>
        <span className={styles.optionLabel}>{allLabel}</span>
      </div>

      {options.length > 0 ? <div className={styles.divider} aria-hidden="true" /> : null}

      {options.map((option, index) => {
        const itemIndex = index + 1;
        const selected = selectedSet.has(option.value);
        const highlighted = resolvedHighlightedIndex === itemIndex;
        return (
          <div
            key={option.value}
            id={`${selectId}-option-${itemIndex}`}
            role="option"
            aria-selected={selected}
            className={[
              styles.option,
              selected ? styles.optionActive : '',
              highlighted ? styles.optionHighlighted : '',
            ]
              .filter(Boolean)
              .join(' ')}
            onMouseDown={handleOptionMouseDown}
            onMouseEnter={() => setHighlightedIndex(itemIndex)}
            onClick={() => handleOptionClick(option.value, itemIndex)}
          >
            <span
              className={[styles.checkbox, selected ? styles.checkboxChecked : '']
                .filter(Boolean)
                .join(' ')}
              aria-hidden="true"
            >
              {selected ? <IconCheck size={12} /> : null}
            </span>
            <span className={styles.optionLabel}>{option.label}</span>
          </div>
        );
      })}
    </div>
  ) : null;

  return (
    <div
      ref={wrapRef}
      className={[styles.wrap, fullWidth ? styles.wrapFullWidth : '', className]
        .filter(Boolean)
        .join(' ')}
    >
      <div
        className={[
          styles.control,
          size === 'sm' ? styles.controlSm : '',
          values.length > 0 ? styles.triggerActive : '',
          isOpen ? styles.controlOpen : '',
          disabled ? styles.controlDisabled : '',
          triggerClassName,
        ]
          .filter(Boolean)
          .join(' ')}
      >
        <button
          ref={triggerRef}
          id={selectId}
          type="button"
          role="combobox"
          disabled={disabled}
          aria-label={ariaLabel}
          aria-haspopup="listbox"
          aria-expanded={isOpen}
          aria-controls={isOpen ? listboxId : undefined}
          aria-activedescendant={activeDescendantId}
          title={summaryText}
          className={[styles.trigger, size === 'sm' ? styles.triggerSm : '']
            .filter(Boolean)
            .join(' ')}
          onClick={() => (isOpen ? closeDropdown(false) : openDropdown())}
          onKeyDown={handleKeyDown}
        >
          <span className={styles.triggerText}>{summaryText}</span>
          <span className={styles.triggerMeta}>
            {values.length > 1 ? <span className={styles.countBadge}>{values.length}</span> : null}
            <span className={styles.triggerIcon} aria-hidden="true">
              <IconChevronDown size={14} />
            </span>
          </span>
        </button>
        {values.length > 0 ? (
          <button
            type="button"
            disabled={disabled}
            className={styles.clearBtn}
            aria-label={clearLabel ?? allLabel}
            title={clearLabel ?? allLabel}
            onClick={handleClear}
          >
            <IconX size={12} />
          </button>
        ) : null}
      </div>
      {dropdownNode && typeof document !== 'undefined'
        ? createPortal(dropdownNode, document.body)
        : dropdownNode}
    </div>
  );
}
