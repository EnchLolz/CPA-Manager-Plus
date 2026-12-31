import { useLayoutEffect, useRef, type ReactNode } from 'react';

export interface NavSelectionHighlightProps {
  /** Key of the currently active nav item (matched against `[data-nav-highlight-key]`). */
  activeKey: string | null;
  /**
   * Layout epoch key (changes on sidebar collapse/expand, pin edit mode toggle,
   * or expanded section list changes). Changes snap the indicator immediately
   * instead of sliding across shifting layout geometry.
   */
  layoutKey: string;
  children: ReactNode;
  className?: string;
}

function prefersReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  );
}

function escapeAttributeValue(value: string): string {
  if (typeof CSS !== 'undefined' && typeof CSS.escape === 'function') {
    return CSS.escape(value);
  }
  return value.replace(/["\\]/g, '\\$&');
}

export function NavSelectionHighlight({
  activeKey,
  layoutKey,
  children,
  className,
}: NavSelectionHighlightProps) {
  const frameRef = useRef<HTMLDivElement | null>(null);
  const indicatorRef = useRef<HTMLSpanElement | null>(null);
  const hasMeasuredRef = useRef(false);
  const wasVisibleRef = useRef(false);
  const lastLayoutKeyRef = useRef(layoutKey);
  const lastFrameSizeRef = useRef<{ width: number; height: number } | null>(null);
  const measureFnRef = useRef<((forceSnap: boolean) => void) | null>(null);

  useLayoutEffect(() => {
    const measureAndPosition = (forceSnap: boolean) => {
      const frame = frameRef.current;
      const indicator = indicatorRef.current;
      if (
        !frame ||
        !indicator ||
        typeof frame.querySelector !== 'function' ||
        typeof frame.getBoundingClientRect !== 'function'
      ) {
        return;
      }

      const target =
        (activeKey
          ? frame.querySelector<HTMLElement>(
              `[data-nav-highlight-key="${escapeAttributeValue(activeKey)}"]`
            )
          : null) ??
        frame.querySelector<HTMLElement>('.nav-item.active, .nav-item.section-has-active');

      if (!target || typeof target.getBoundingClientRect !== 'function') {
        indicator.style.opacity = '0';
        frame.classList?.toggle?.('has-active-highlight', false);
        indicator.classList?.toggle?.('nav-selection-highlight--section', false);
        wasVisibleRef.current = false;
        return;
      }

      const frameRect = frame.getBoundingClientRect();
      const targetRect = target.getBoundingClientRect();
      if (targetRect.width <= 0 || targetRect.height <= 0) {
        indicator.style.opacity = '0';
        frame.classList?.toggle?.('has-active-highlight', false);
        indicator.classList?.toggle?.('nav-selection-highlight--section', false);
        wasVisibleRef.current = false;
        return;
      }

      const top = targetRect.top - frameRect.top;
      const left = targetRect.left - frameRect.left;
      const width = targetRect.width;
      const height = targetRect.height;
      const isSectionVariant =
        Boolean(target.classList?.contains?.('section-has-active')) &&
        !target.classList?.contains?.('active');

      indicator.classList?.toggle?.('nav-selection-highlight--section', isSectionVariant);
      frame.classList?.toggle?.('has-active-highlight', true);

      const reducedMotion = prefersReducedMotion();
      const shouldSnap = forceSnap || !hasMeasuredRef.current || reducedMotion;

      if (shouldSnap) {
        indicator.style.transition = 'none';
        indicator.style.left = `${left}px`;
        indicator.style.width = `${width}px`;
        indicator.style.height = `${height}px`;
        indicator.style.transform = `translate3d(0, ${top}px, 0)`;
        indicator.style.opacity = '1';
        void indicator.offsetHeight;
        indicator.style.transition = '';
      } else if (!wasVisibleRef.current) {
        // Position before fading in so the indicator never glides from the top edge.
        indicator.style.transition = 'none';
        indicator.style.left = `${left}px`;
        indicator.style.width = `${width}px`;
        indicator.style.height = `${height}px`;
        indicator.style.transform = `translate3d(0, ${top}px, 0)`;
        indicator.style.opacity = '0';
        void indicator.offsetHeight;
        indicator.style.transition = '';
        indicator.style.opacity = '1';
      } else {
        indicator.style.left = `${left}px`;
        indicator.style.width = `${width}px`;
        indicator.style.height = `${height}px`;
        indicator.style.transform = `translate3d(0, ${top}px, 0)`;
        indicator.style.opacity = '1';
      }

      hasMeasuredRef.current = true;
      wasVisibleRef.current = true;
    };

    measureFnRef.current = measureAndPosition;

    const layoutChanged = lastLayoutKeyRef.current !== layoutKey;
    lastLayoutKeyRef.current = layoutKey;
    measureAndPosition(layoutChanged);
  }, [activeKey, layoutKey, className]);

  useLayoutEffect(() => {
    const frame = frameRef.current;
    if (!frame || typeof frame.getBoundingClientRect !== 'function') {
      return;
    }

    const initialRect = frame.getBoundingClientRect();
    lastFrameSizeRef.current = { width: initialRect.width, height: initialRect.height };

    const handleFrameResize = () => {
      const currentFrame = frameRef.current;
      if (!currentFrame || typeof currentFrame.getBoundingClientRect !== 'function') {
        return;
      }
      const nextRect = currentFrame.getBoundingClientRect();
      const prevSize = lastFrameSizeRef.current;
      if (
        prevSize &&
        Math.abs(prevSize.width - nextRect.width) < 0.5 &&
        Math.abs(prevSize.height - nextRect.height) < 0.5
      ) {
        return;
      }
      lastFrameSizeRef.current = { width: nextRect.width, height: nextRect.height };
      measureFnRef.current?.(true);
    };

    const resizeObserver =
      typeof ResizeObserver !== 'undefined' ? new ResizeObserver(handleFrameResize) : null;
    resizeObserver?.observe(frame);

    const handleWindowResize = () => {
      measureFnRef.current?.(true);
    };
    if (typeof window !== 'undefined') {
      window.addEventListener?.('resize', handleWindowResize);
    }

    return () => {
      resizeObserver?.disconnect();
      if (typeof window !== 'undefined') {
        window.removeEventListener?.('resize', handleWindowResize);
      }
    };
  }, []);

  const rootClassName = className ? `nav-highlight-frame ${className}` : 'nav-highlight-frame';

  return (
    <div ref={frameRef} className={rootClassName}>
      <span ref={indicatorRef} className="nav-selection-highlight" aria-hidden="true" />
      {children}
    </div>
  );
}
