import {
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
  type PointerEvent as ReactPointerEvent,
  type PropsWithChildren,
  type Ref,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';
import { useTranslation } from 'react-i18next';
import { useIsRouteActive } from '@/router/routeActivity';
import { IconX } from './icons';
import { isImeComposingKeyEvent } from './imeGuard';
import {
  acquireOverlayScrollLock,
  getOverlayFocusableElements,
  hasOpenModal,
  isTopmostDrawer,
  registerOpenDrawer,
} from './overlayEscapeStack';
import styles from './Drawer.module.scss';

interface DrawerProps {
  open: boolean;
  title?: ReactNode;
  onClose: () => void;
  /** 返回 false 时取消本次关闭；异步检查会在关闭动画开始前完成。 */
  onBeforeClose?: () => boolean | Promise<boolean>;
  footer?: ReactNode;
  /** 桌面端面板宽度，移动端自动转为底部全宽弹层 */
  width?: number | string;
  className?: string;
  /** 可选的正文滚动容器引用，供需要在内容切换时归零滚动位置的调用方使用。 */
  bodyRef?: Ref<HTMLDivElement>;
  closeLabel?: string;
  closeDisabled?: boolean;
}

type DrawerPhase = 'closed' | 'entering' | 'closing';

const CLOSE_ANIMATION_DURATION = 280;
const CLOSE_RECONCILE_DELAY = 100;

export function Drawer({
  open,
  title,
  onClose,
  onBeforeClose,
  footer,
  width = 420,
  className,
  bodyRef,
  closeLabel,
  closeDisabled = false,
  children,
}: PropsWithChildren<DrawerProps>) {
  const { t } = useTranslation();
  const titleId = useId();
  const resolvedCloseLabel = closeLabel || t('common.close');
  const isRouteActive = useIsRouteActive();
  const effectiveOpen = open && isRouteActive;
  const [phase, setPhase] = useState<DrawerPhase>('closed');
  if (!isRouteActive && phase !== 'closed') {
    setPhase('closed');
  }
  const phaseRef = useRef<DrawerPhase>(phase);
  phaseRef.current = phase;
  const isRouteActiveRef = useRef(isRouteActive);
  isRouteActiveRef.current = isRouteActive;
  const mountedRef = useRef(true);
  const closeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const reconcileTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const closeRequestPendingRef = useRef(false);
  const closeRequestTokenRef = useRef(0);
  const internalCloseCompletedRef = useRef(false);
  const previousOpenRef = useRef(effectiveOpen);
  const openRef = useRef(effectiveOpen);
  openRef.current = effectiveOpen;
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  const onBeforeCloseRef = useRef(onBeforeClose);
  onBeforeCloseRef.current = onBeforeClose;
  const closeDisabledRef = useRef(closeDisabled);
  closeDisabledRef.current = closeDisabled;
  const panelRef = useRef<HTMLDivElement | null>(null);
  const previouslyFocusedRef = useRef<HTMLElement | null>(null);
  const overlayPointerIdsRef = useRef<Set<number>>(new Set());

  const getFocusableElements = useCallback(() => getOverlayFocusableElements(panelRef.current), []);

  const startClose = useCallback((notifyParent: boolean) => {
    if (closeTimerRef.current !== null || (!openRef.current && phaseRef.current === 'closed')) {
      return;
    }
    if (reconcileTimerRef.current !== null) {
      globalThis.clearTimeout(reconcileTimerRef.current);
      reconcileTimerRef.current = null;
    }
    setPhase('closing');
    closeTimerRef.current = globalThis.setTimeout(() => {
      closeTimerRef.current = null;
      if (notifyParent && closeDisabledRef.current && openRef.current) {
        internalCloseCompletedRef.current = false;
        setPhase('entering');
        return;
      }
      if (notifyParent && openRef.current) {
        // Keep closing state until parent flips `open` to false so async `onClose`
        // (such as URL search-param updates) never flashes the drawer back open.
        // If the parent declines to close, reconcile back to `entering` after a short grace window.
        internalCloseCompletedRef.current = true;
        try {
          onCloseRef.current();
        } finally {
          if (openRef.current && internalCloseCompletedRef.current) {
            reconcileTimerRef.current = globalThis.setTimeout(() => {
              reconcileTimerRef.current = null;
              if (openRef.current && internalCloseCompletedRef.current) {
                internalCloseCompletedRef.current = false;
                setPhase('entering');
              }
            }, CLOSE_RECONCILE_DELAY);
          }
        }
      } else {
        internalCloseCompletedRef.current = false;
        setPhase('closed');
      }
    }, CLOSE_ANIMATION_DURATION);
  }, []);

  useEffect(() => {
    let cancelled = false;
    if (reconcileTimerRef.current !== null) {
      globalThis.clearTimeout(reconcileTimerRef.current);
      reconcileTimerRef.current = null;
    }

    if (previousOpenRef.current !== effectiveOpen) {
      previousOpenRef.current = effectiveOpen;
      closeRequestTokenRef.current += 1;
      closeRequestPendingRef.current = false;
      overlayPointerIdsRef.current.clear();
    }

    if (!isRouteActive) {
      internalCloseCompletedRef.current = false;
      if (closeTimerRef.current !== null) {
        globalThis.clearTimeout(closeTimerRef.current);
        closeTimerRef.current = null;
      }
    } else if (effectiveOpen) {
      internalCloseCompletedRef.current = false;
      if (closeTimerRef.current !== null) {
        globalThis.clearTimeout(closeTimerRef.current);
        closeTimerRef.current = null;
      }
      queueMicrotask(() => {
        if (cancelled) return;
        setPhase('entering');
      });
    } else if (internalCloseCompletedRef.current) {
      internalCloseCompletedRef.current = false;
      queueMicrotask(() => {
        if (cancelled) return;
        setPhase('closed');
      });
    } else if (
      phaseRef.current === 'entering' ||
      (phaseRef.current === 'closing' && closeTimerRef.current === null)
    ) {
      queueMicrotask(() => {
        if (cancelled) return;
        startClose(false);
      });
    }

    return () => {
      cancelled = true;
    };
  }, [effectiveOpen, isRouteActive, startClose]);

  useEffect(() => {
    if (!closeDisabled || !effectiveOpen) return;
    closeRequestTokenRef.current += 1;
    closeRequestPendingRef.current = false;
    const wasClosing =
      phaseRef.current === 'closing' ||
      closeTimerRef.current !== null ||
      internalCloseCompletedRef.current;
    if (closeTimerRef.current !== null) {
      globalThis.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
    if (reconcileTimerRef.current !== null) {
      globalThis.clearTimeout(reconcileTimerRef.current);
      reconcileTimerRef.current = null;
    }
    internalCloseCompletedRef.current = false;
    if (wasClosing) {
      queueMicrotask(() => {
        if (!mountedRef.current || !openRef.current || closeTimerRef.current !== null) return;
        setPhase('entering');
      });
    }
  }, [closeDisabled, effectiveOpen]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      closeRequestTokenRef.current += 1;
      if (closeTimerRef.current !== null) {
        globalThis.clearTimeout(closeTimerRef.current);
      }
      if (reconcileTimerRef.current !== null) {
        globalThis.clearTimeout(reconcileTimerRef.current);
      }
    };
  }, []);

  const handleClose = useCallback(async () => {
    if (
      closeDisabled ||
      closeTimerRef.current !== null ||
      closeRequestPendingRef.current ||
      internalCloseCompletedRef.current
    ) {
      return;
    }

    closeRequestPendingRef.current = true;
    const requestToken = closeRequestTokenRef.current + 1;
    closeRequestTokenRef.current = requestToken;
    try {
      const guard = onBeforeCloseRef.current;
      const allowed = guard ? await guard() : true;
      if (
        closeRequestTokenRef.current !== requestToken ||
        allowed === false ||
        closeDisabledRef.current ||
        !openRef.current
      ) {
        return;
      }
      startClose(true);
    } catch {
      // 关闭前检查失败时保持抽屉打开，避免意外丢失用户输入。
    } finally {
      if (closeRequestTokenRef.current === requestToken) {
        closeRequestPendingRef.current = false;
      }
    }
  }, [closeDisabled, startClose]);

  // 按 pointerId 配对：仅当同一指针在遮罩上按下且在遮罩上释放时才关闭。
  // 避免「面板内拖选到遮罩释放」与多指针交错状态互相覆盖。
  const handleOverlayPointerDown = useCallback((event: ReactPointerEvent<HTMLDivElement>) => {
    if (event.target === event.currentTarget && event.button === 0) {
      overlayPointerIdsRef.current.add(event.pointerId);
    } else {
      overlayPointerIdsRef.current.delete(event.pointerId);
    }
  }, []);

  const handleOverlayPointerUp = useCallback(
    (event: ReactPointerEvent<HTMLDivElement>) => {
      const startedOnOverlay = overlayPointerIdsRef.current.delete(event.pointerId);

      if (startedOnOverlay && event.target === event.currentTarget && event.button === 0) {
        void handleClose();
      }
    },
    [handleClose]
  );

  const handleOverlayPointerCancel = useCallback((event: ReactPointerEvent<HTMLDivElement>) => {
    overlayPointerIdsRef.current.delete(event.pointerId);
  }, []);

  const isVisible = isRouteActive && phase !== 'closed';
  const isClosing = isRouteActive && phase === 'closing';
  const isActive = effectiveOpen || isVisible;

  useEffect(() => {
    if (!isActive) return;
    return acquireOverlayScrollLock('drawer');
  }, [isActive]);

  useEffect(() => {
    if (!isActive || typeof document === 'undefined') return;
    previouslyFocusedRef.current =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;
    return () => {
      const target = previouslyFocusedRef.current;
      previouslyFocusedRef.current = null;
      if (isRouteActiveRef.current && typeof target?.focus === 'function') {
        target.focus();
      }
    };
  }, [isActive]);

  useEffect(() => {
    if (!effectiveOpen || typeof document === 'undefined' || typeof window === 'undefined') return;

    const focusTimer = globalThis.setTimeout(() => {
      if (typeof panelRef.current?.focus === 'function') {
        panelRef.current.focus();
      }
    }, 0);

    return () => globalThis.clearTimeout(focusTimer);
  }, [effectiveOpen]);

  const drawerTokenRef = useRef<symbol | null>(null);

  useEffect(() => {
    if (!isActive || typeof document === 'undefined') return;
    const unregisterDrawer = registerOpenDrawer();
    drawerTokenRef.current = unregisterDrawer.token;
    return () => {
      drawerTokenRef.current = null;
      unregisterDrawer();
    };
  }, [isActive]);

  useEffect(() => {
    if (!isActive || typeof document === 'undefined') return;

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        const token = drawerTokenRef.current;
        if (
          !token ||
          hasOpenModal() ||
          event.defaultPrevented ||
          isImeComposingKeyEvent(event) ||
          !isTopmostDrawer(token)
        ) {
          return;
        }
        event.preventDefault();
        event.stopImmediatePropagation?.();
        if (isClosing || !effectiveOpen) return;
        void handleClose();
        return;
      }

      if (event.key !== 'Tab') return;

      const token = drawerTokenRef.current;
      if (!token || hasOpenModal() || !isTopmostDrawer(token)) return;
      if (isClosing || !effectiveOpen) {
        event.preventDefault();
        return;
      }

      const focusableElements = getFocusableElements();
      if (focusableElements.length === 0) {
        event.preventDefault();
        if (typeof panelRef.current?.focus === 'function') {
          panelRef.current.focus();
        }
        return;
      }

      const firstElement = focusableElements[0];
      const lastElement = focusableElements[focusableElements.length - 1];
      const activeElement = document.activeElement as HTMLElement | null;
      const isInsideDrawer =
        activeElement !== null &&
        (activeElement === panelRef.current ||
          focusableElements.includes(activeElement) ||
          Boolean(
            typeof panelRef.current?.contains === 'function' &&
              panelRef.current.contains(activeElement)
          ));

      if (event.shiftKey) {
        if (
          !isInsideDrawer ||
          activeElement === firstElement ||
          activeElement === panelRef.current
        ) {
          event.preventDefault();
          lastElement.focus();
        }
        return;
      }

      if (!isInsideDrawer || activeElement === lastElement) {
        event.preventDefault();
        firstElement.focus();
      }
    };

    document.addEventListener('keydown', handleKeyDown);
    return () => {
      document.removeEventListener('keydown', handleKeyDown);
    };
  }, [effectiveOpen, getFocusableElements, handleClose, isActive, isClosing]);
  if (!isVisible) return null;

  const overlayClass = [
    styles.overlay,
    isClosing ? styles.overlayClosing : styles.overlayEntering,
  ].join(' ');
  const panelClass = [
    styles.panel,
    isClosing ? styles.panelClosing : styles.panelEntering,
    className,
  ]
    .filter(Boolean)
    .join(' ');

  const drawerContent = (
    <div
      className={overlayClass}
      onPointerDown={handleOverlayPointerDown}
      onPointerUp={handleOverlayPointerUp}
      onPointerCancel={handleOverlayPointerCancel}
    >
      <div
        ref={panelRef}
        className={panelClass}
        style={{ width }}
        role="dialog"
        aria-modal="true"
        aria-labelledby={title ? titleId : undefined}
        tabIndex={-1}
        onClick={(event) => event.stopPropagation()}
      >
        <div className={styles.header}>
          <div className={styles.title} id={title ? titleId : undefined}>
            {title}
          </div>
          <button
            type="button"
            className={styles.closeButton}
            disabled={closeDisabled}
            onClick={() => void handleClose()}
            aria-label={resolvedCloseLabel}
            title={resolvedCloseLabel}
          >
            <IconX size={18} />
          </button>
        </div>
        <div ref={bodyRef} className={styles.body}>
          {children}
        </div>
        {footer && <div className={styles.footer}>{footer}</div>}
      </div>
    </div>
  );

  if (typeof document === 'undefined') {
    return drawerContent;
  }

  return createPortal(drawerContent, document.body);
}
