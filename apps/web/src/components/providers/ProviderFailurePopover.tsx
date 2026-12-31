import {
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from 'react';
import { createPortal } from 'react-dom';
import { useTranslation } from 'react-i18next';
import { IconCheck, IconCopy } from '@/components/ui/icons';
import {
  resolveInfoTooltipPosition,
  type InfoTooltipPosition,
} from '@/components/ui/InfoTooltip';
import { copyToClipboard } from '@/utils/clipboard';
import {
  formatCompactTimestamp,
  formatProviderFailureSummary,
} from './ProviderTable/formatters';
import type { ProviderLatestFailure } from './ProviderTable/rowData';
import styles from './ProviderFailurePopover.module.scss';

export interface ProviderFailurePopoverProps {
  failure: ProviderLatestFailure;
  className?: string;
  ariaLabel?: string;
  children: ReactNode;
}

export function ProviderFailurePopover({
  failure,
  className = '',
  ariaLabel,
  children,
}: ProviderFailurePopoverProps) {
  const { t, i18n } = useTranslation();
  const popoverId = useId();
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const popoverRef = useRef<HTMLDivElement | null>(null);
  const closeTimerRef = useRef<number | undefined>(undefined);
  const copiedTimerRef = useRef<number | undefined>(undefined);
  const triggerHoveredRef = useRef(false);
  const popoverHoveredRef = useRef(false);
  const triggerFocusedRef = useRef(false);
  const [open, setOpen] = useState(false);
  const [pinned, setPinned] = useState(false);
  const [copied, setCopied] = useState(false);
  const [position, setPosition] = useState<InfoTooltipPosition | null>(null);
  const isBrowser = typeof document !== 'undefined';

  const parsedSummary = useMemo(
    () => formatProviderFailureSummary(failure.summary || failure.errorCode),
    [failure.errorCode, failure.summary]
  );

  const statusLabel = useMemo(() => {
    if (failure.statusCode) return `HTTP ${failure.statusCode}`;
    if (failure.errorCode) return failure.errorCode;
    return t('ai_providers.latest_failure_fallback', { defaultValue: '异常' });
  }, [failure.errorCode, failure.statusCode, t]);

  const failureTimeFull = useMemo(
    () => formatCompactTimestamp(failure.timestampMs, i18n?.language).full,
    [failure.timestampMs, i18n?.language]
  );

  const copyPayload = useMemo(() => {
    const parts = [statusLabel, failureTimeFull, parsedSummary.raw || parsedSummary.headline].filter(
      Boolean
    );
    return parts.join(' · ');
  }, [failureTimeFull, parsedSummary.headline, parsedSummary.raw, statusLabel]);

  const updatePosition = useCallback(() => {
    if (!triggerRef.current || typeof window === 'undefined') return;
    setPosition(
      resolveInfoTooltipPosition(
        triggerRef.current.getBoundingClientRect(),
        window.innerWidth,
        window.innerHeight
      )
    );
  }, []);

  const clearCloseTimer = useCallback(() => {
    clearTimeout(closeTimerRef.current);
    closeTimerRef.current = undefined;
  }, []);

  const openPopover = useCallback(() => {
    clearCloseTimer();
    updatePosition();
    setOpen(true);
  }, [clearCloseTimer, updatePosition]);

  const closePopover = useCallback(() => {
    clearCloseTimer();
    setPinned(false);
    setOpen(false);
  }, [clearCloseTimer]);

  const scheduleHide = useCallback(() => {
    clearCloseTimer();
    closeTimerRef.current = window.setTimeout(() => {
      closeTimerRef.current = undefined;
      if (
        !pinned &&
        !triggerHoveredRef.current &&
        !popoverHoveredRef.current &&
        !triggerFocusedRef.current
      ) {
        setOpen(false);
      }
    }, 140);
  }, [clearCloseTimer, pinned]);

  const handleMouseEnter = useCallback(() => {
    triggerHoveredRef.current = true;
    openPopover();
  }, [openPopover]);

  const handleMouseLeave = useCallback(() => {
    triggerHoveredRef.current = false;
    if (!pinned) scheduleHide();
  }, [pinned, scheduleHide]);

  const handleFocus = useCallback(() => {
    triggerFocusedRef.current = true;
    openPopover();
  }, [openPopover]);

  const handleBlur = useCallback(() => {
    triggerFocusedRef.current = false;
    if (!pinned && !triggerHoveredRef.current && !popoverHoveredRef.current) {
      scheduleHide();
    }
  }, [pinned, scheduleHide]);

  const handleClick = useCallback(
    (event: ReactMouseEvent<HTMLButtonElement>) => {
      event.stopPropagation();
      clearCloseTimer();
      if (pinned && open) {
        setPinned(false);
        setOpen(false);
      } else {
        updatePosition();
        setPinned(true);
        setOpen(true);
      }
    },
    [clearCloseTimer, open, pinned, updatePosition]
  );

  const handleTriggerKeyDown = useCallback(
    (event: ReactKeyboardEvent<HTMLButtonElement>) => {
      if (event.key === 'Escape' && open) {
        event.preventDefault();
        event.stopPropagation();
        closePopover();
      } else if (event.key === 'Enter' || event.key === ' ') {
        event.stopPropagation();
      }
    },
    [closePopover, open]
  );

  const handleCopy = useCallback(
    async (event: ReactMouseEvent<HTMLButtonElement>) => {
      event.stopPropagation();
      if (!copyPayload) return;
      const ok = await copyToClipboard(copyPayload);
      if (!ok) return;
      setCopied(true);
      clearTimeout(copiedTimerRef.current);
      copiedTimerRef.current = window.setTimeout(() => {
        copiedTimerRef.current = undefined;
        setCopied(false);
      }, 1500);
    },
    [copyPayload]
  );

  useEffect(() => {
    if (!open || typeof window === 'undefined') return undefined;
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        event.stopPropagation();
        closePopover();
      }
    };
    const handlePointerDown = (event: MouseEvent) => {
      const target = event.target as Node | null;
      if (!target) return;
      if (triggerRef.current?.contains(target) || popoverRef.current?.contains(target)) {
        return;
      }
      closePopover();
    };
    window.addEventListener('resize', updatePosition);
    window.addEventListener('scroll', updatePosition, true);
    window.addEventListener('keydown', handleKeyDown, true);
    document.addEventListener('mousedown', handlePointerDown);
    return () => {
      window.removeEventListener('resize', updatePosition);
      window.removeEventListener('scroll', updatePosition, true);
      window.removeEventListener('keydown', handleKeyDown, true);
      document.removeEventListener('mousedown', handlePointerDown);
    };
  }, [closePopover, open, updatePosition]);

  useEffect(
    () => () => {
      clearCloseTimer();
      clearTimeout(copiedTimerRef.current);
      copiedTimerRef.current = undefined;
    },
    [clearCloseTimer]
  );

  const popoverNode = (
    <div
      ref={popoverRef}
      id={popoverId}
      role="tooltip"
      className={styles.popover}
      style={isBrowser ? position?.style : undefined}
      data-placement={position?.placement}
      data-provider-failure-popover="true"
      onClick={(event) => event.stopPropagation()}
      onMouseEnter={() => {
        popoverHoveredRef.current = true;
        clearCloseTimer();
      }}
      onMouseLeave={() => {
        popoverHoveredRef.current = false;
        if (!pinned) scheduleHide();
      }}
    >
      <div className={styles.popoverHeader}>
        <div className={styles.popoverMeta}>
          <span className={styles.popoverStatusPill}>{statusLabel}</span>
          {failureTimeFull ? <span className={styles.popoverTime}>{failureTimeFull}</span> : null}
        </div>
        {copyPayload ? (
          <button
            type="button"
            className={styles.copyBtn}
            onClick={(event) => void handleCopy(event)}
          >
            {copied ? <IconCheck size={11} /> : <IconCopy size={11} />}
            <span>
              {copied
                ? t('common.copied', { defaultValue: '已复制' })
                : t('common.copy', { defaultValue: '复制' })}
            </span>
          </button>
        ) : null}
      </div>

      {parsedSummary.headline ? (
        <div className={styles.popoverHeadline}>{parsedSummary.headline}</div>
      ) : null}

      {parsedSummary.extracted && parsedSummary.raw && parsedSummary.raw !== parsedSummary.headline ? (
        <div className={styles.popoverRaw}>{parsedSummary.raw}</div>
      ) : null}
    </div>
  );

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        className={[styles.triggerButton, className].filter(Boolean).join(' ')}
        aria-label={ariaLabel}
        aria-expanded={open}
        aria-describedby={open ? popoverId : undefined}
        onMouseEnter={handleMouseEnter}
        onMouseLeave={handleMouseLeave}
        onFocus={handleFocus}
        onBlur={handleBlur}
        onClick={handleClick}
        onKeyDown={handleTriggerKeyDown}
        data-provider-failure-trigger="true"
      >
        {children}
      </button>
      {open && !isBrowser ? popoverNode : null}
      {open && isBrowser && position ? createPortal(popoverNode, document.body) : null}
    </>
  );
}
