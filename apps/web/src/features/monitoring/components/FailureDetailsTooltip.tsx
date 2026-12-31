import {
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type CSSProperties,
  type FocusEvent,
  type KeyboardEvent,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';
import { useIsRouteActive } from '@/router/routeActivity';
import { ErrorActionLink } from '@/components/common/ErrorActionLink';
import type { AntigravityErrorActionLink } from '@/utils/antigravityErrorLinks';
import { IconCopy } from '@/components/ui/icons';
import styles from './FailureDetailsTooltip.module.scss';

const VIEWPORT_MARGIN = 12;
const TOOLTIP_OFFSET = 8;
const TOOLTIP_MAX_WIDTH = 420;
const TOOLTIP_MAX_HEIGHT = 240;
const CLOSE_DELAY_MS = 120;

type TooltipPlacement = 'above' | 'below';

type TooltipPosition = {
  placement: TooltipPlacement;
  style: CSSProperties;
};

type FailureDetailsTooltipProps = {
  children: ReactNode;
  ariaLabel: string;
  statusText?: string;
  detailLines: string[];
  actionLink?: AntigravityErrorActionLink | null;
  copyText: string;
  copyLabel: string;
  tooltipId?: string;
  onCopy: (text: string) => void;
};

const clampNumber = (value: number, min: number, max: number) =>
  Math.min(Math.max(value, min), max);

const resolveTooltipPosition = (anchor: HTMLElement): TooltipPosition | null => {
  if (typeof window === 'undefined') return null;

  const rect = anchor.getBoundingClientRect();
  const viewportWidth = window.innerWidth;
  const viewportHeight = window.innerHeight;
  const maxWidth = Math.max(
    220,
    Math.min(TOOLTIP_MAX_WIDTH, Math.max(0, viewportWidth - VIEWPORT_MARGIN * 2))
  );
  const left = clampNumber(
    rect.left,
    VIEWPORT_MARGIN,
    Math.max(VIEWPORT_MARGIN, viewportWidth - maxWidth - VIEWPORT_MARGIN)
  );
  const spaceBelow = viewportHeight - rect.bottom - VIEWPORT_MARGIN - TOOLTIP_OFFSET;
  const spaceAbove = rect.top - VIEWPORT_MARGIN - TOOLTIP_OFFSET;
  const placement: TooltipPlacement =
    spaceBelow >= TOOLTIP_MAX_HEIGHT || spaceBelow >= spaceAbove ? 'below' : 'above';
  const availableHeight = Math.max(0, placement === 'below' ? spaceBelow : spaceAbove);
  const maxHeight = Math.min(TOOLTIP_MAX_HEIGHT, availableHeight);
  const baseStyle: CSSProperties = {
    left,
    maxHeight,
    maxWidth,
  };

  return placement === 'below'
    ? {
        placement,
        style: {
          ...baseStyle,
          top: rect.bottom + TOOLTIP_OFFSET,
        },
      }
    : {
        placement,
        style: {
          ...baseStyle,
          bottom: viewportHeight - rect.top + TOOLTIP_OFFSET,
        },
      };
};

const isNodeInside = (element: HTMLElement | null, target: EventTarget | null) => {
  if (!element || typeof Node === 'undefined' || !(target instanceof Node)) return false;
  return element.contains(target);
};

export function FailureDetailsTooltip({
  children,
  ariaLabel,
  statusText,
  detailLines,
  actionLink,
  copyText,
  copyLabel,
  tooltipId,
  onCopy,
}: FailureDetailsTooltipProps) {
  const isRouteActive = useIsRouteActive();
  const generatedTooltipId = useId();
  const resolvedTooltipId = tooltipId ?? `${generatedTooltipId}-failure-tooltip`;
  const triggerRef = useRef<HTMLSpanElement | null>(null);
  const tooltipRef = useRef<HTMLSpanElement | null>(null);
  const closeTimerRef = useRef<number | null>(null);
  const rafRef = useRef<number | null>(null);
  const [open, setOpen] = useState(false);
  if (!isRouteActive && open) {
    setOpen(false);
  }
  const [tooltipPosition, setTooltipPosition] = useState<TooltipPosition | null>(null);
  const isBrowser = typeof document !== 'undefined';
  const effectiveOpen = open && isRouteActive;
  const clearCloseTimer = useCallback(() => {
    if (closeTimerRef.current === null || typeof window === 'undefined') return;
    window.clearTimeout(closeTimerRef.current);
    closeTimerRef.current = null;
  }, []);

  const updateTooltipPosition = useCallback(() => {
    if (!triggerRef.current) return;
    const nextPosition = resolveTooltipPosition(triggerRef.current);
    if (nextPosition) {
      setTooltipPosition(nextPosition);
    }
  }, []);

  const scheduleTooltipPositionUpdate = useCallback(() => {
    if (typeof window === 'undefined') return;
    if (rafRef.current !== null) {
      window.cancelAnimationFrame(rafRef.current);
    }
    rafRef.current = window.requestAnimationFrame(() => {
      rafRef.current = null;
      updateTooltipPosition();
    });
  }, [updateTooltipPosition]);

  const suppressNextFocusOpenRef = useRef(false);

  const focusTriggerWithoutReopen = useCallback(() => {
    suppressNextFocusOpenRef.current = true;
    try {
      triggerRef.current?.focus();
    } finally {
      suppressNextFocusOpenRef.current = false;
    }
  }, []);
  const showTooltip = useCallback(() => {
    if (!isRouteActive) return;
    clearCloseTimer();
    updateTooltipPosition();
    setOpen(true);
  }, [clearCloseTimer, isRouteActive, updateTooltipPosition]);

  const handleTriggerFocus = useCallback(
    (event: FocusEvent<HTMLSpanElement>) => {
      if (event.target !== event.currentTarget) return;
      if (suppressNextFocusOpenRef.current) {
        suppressNextFocusOpenRef.current = false;
        return;
      }
      showTooltip();
    },
    [showTooltip]
  );

  const requestHideTooltip = useCallback(() => {
    clearCloseTimer();
    if (typeof window === 'undefined') {
      setOpen(false);
      return;
    }
    closeTimerRef.current = window.setTimeout(() => {
      closeTimerRef.current = null;
      setOpen(false);
    }, CLOSE_DELAY_MS);
  }, [clearCloseTimer]);

  const handleBlur = useCallback(
    (event: FocusEvent<HTMLElement>) => {
      const nextTarget = event.relatedTarget;
      if (
        isNodeInside(triggerRef.current, nextTarget) ||
        isNodeInside(tooltipRef.current, nextTarget)
      ) {
        return;
      }
      requestHideTooltip();
    },
    [requestHideTooltip]
  );

  const getTooltipFocusables = useCallback((): HTMLElement[] => {
    if (!tooltipRef.current) return [];
    return Array.from(
      tooltipRef.current.querySelectorAll<HTMLElement>(
        'a[href], button:not([disabled]), [tabindex]:not([tabindex="-1"])'
      )
    );
  }, []);

  const handleKeyDown = useCallback(
    (event: KeyboardEvent<HTMLSpanElement>) => {
      if (event.target !== event.currentTarget) return;
      if (event.key === 'Escape') {
        event.preventDefault();
        setOpen(false);
        return;
      }
      if (event.key === 'Tab' && !event.shiftKey && effectiveOpen) {
        const focusables = getTooltipFocusables();
        if (focusables.length > 0) {
          event.preventDefault();
          focusables[0].focus();
        }
      }
    },
    [effectiveOpen, getTooltipFocusables]
  );

  const handleTooltipKeyDown = useCallback(
    (event: KeyboardEvent<HTMLSpanElement>) => {
      event.stopPropagation();
      if (event.key === 'Escape') {
        event.preventDefault();
        setOpen(false);
        focusTriggerWithoutReopen();
        return;
      }
      if (event.key === 'Tab') {
        const focusables = getTooltipFocusables();
        if (focusables.length === 0) return;
        const first = focusables[0];
        const last = focusables[focusables.length - 1];
        if (event.shiftKey && event.target === first) {
          event.preventDefault();
          triggerRef.current?.focus();
        } else if (!event.shiftKey && event.target === last) {
          setOpen(false);
          focusTriggerWithoutReopen();
        }
      }
    },
    [focusTriggerWithoutReopen, getTooltipFocusables]
  );

  useEffect(() => {
    return () => {
      clearCloseTimer();
      if (rafRef.current !== null && typeof window !== 'undefined') {
        window.cancelAnimationFrame(rafRef.current);
        rafRef.current = null;
      }
    };
  }, [clearCloseTimer]);

  useEffect(() => {
    if (!effectiveOpen || typeof window === 'undefined') {
      clearCloseTimer();
      if (rafRef.current !== null && typeof window !== 'undefined') {
        window.cancelAnimationFrame(rafRef.current);
        rafRef.current = null;
      }
      return undefined;
    }

    scheduleTooltipPositionUpdate();
    window.addEventListener('resize', scheduleTooltipPositionUpdate);
    window.addEventListener('scroll', scheduleTooltipPositionUpdate, true);

    const handlePointerDown = (event: PointerEvent) => {
      if (
        isNodeInside(triggerRef.current, event.target) ||
        isNodeInside(tooltipRef.current, event.target)
      ) {
        return;
      }
      setOpen(false);
    };
    document.addEventListener('pointerdown', handlePointerDown);

    return () => {
      window.removeEventListener('resize', scheduleTooltipPositionUpdate);
      window.removeEventListener('scroll', scheduleTooltipPositionUpdate, true);
      document.removeEventListener('pointerdown', handlePointerDown);
    };
  }, [clearCloseTimer, effectiveOpen, scheduleTooltipPositionUpdate]);

  const placement = tooltipPosition?.placement ?? 'below';
  const tooltipClassName = [
    styles.tooltip,
    placement === 'above' ? styles.tooltipAbove : styles.tooltipBelow,
    effectiveOpen ? styles.tooltipOpen : '',
  ]
    .filter(Boolean)
    .join(' ');
  const tooltip = (
    <span
      id={resolvedTooltipId}
      ref={tooltipRef}
      role="tooltip"
      className={tooltipClassName}
      style={isBrowser ? tooltipPosition?.style : undefined}
      onMouseEnter={clearCloseTimer}
      onMouseLeave={requestHideTooltip}
      onFocus={showTooltip}
      onBlur={handleBlur}
      onKeyDown={handleTooltipKeyDown}
    >
      <button
        type="button"
        className={styles.copyButton}
        onClick={(event) => {
          event.preventDefault();
          event.stopPropagation();
          onCopy(copyText);
        }}
        title={copyLabel}
        aria-label={copyLabel}
      >
        <IconCopy size={13} />
      </button>
      {statusText ? <span className={styles.status}>{statusText}</span> : null}
      {detailLines.map((line, index) => (
        <span key={`${index}-${line}`} className={styles.body}>
          {line}
        </span>
      ))}
      {actionLink ? <ErrorActionLink link={actionLink} variant="tooltip" /> : null}
    </span>
  );

  return (
    <span
      ref={triggerRef}
      className={styles.trigger}
      tabIndex={0}
      aria-describedby={resolvedTooltipId}
      aria-label={ariaLabel}
      aria-expanded={effectiveOpen}
      onMouseEnter={showTooltip}
      onMouseLeave={requestHideTooltip}
      onFocus={handleTriggerFocus}
      onBlur={handleBlur}
      onClick={showTooltip}
      onKeyDown={handleKeyDown}
    >
      {children}
      {!isBrowser ? tooltip : null}
      {isBrowser && effectiveOpen ? createPortal(tooltip, document.body) : null}
    </span>
  );
}
