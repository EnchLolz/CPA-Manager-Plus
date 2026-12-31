import { useCallback, useEffect, useRef } from 'react';
import { MONOGRAPH_CHAPTERS, type MonographChapterId } from '../model/scenes';

export interface UseDampedChapterPagerOptions {
  enabled: boolean;
  reducedMotion: boolean;
}

const WHEEL_TRIGGER_PX = 16;
const WHEEL_GESTURE_RESET_MS = 180;
const INERTIA_GAP_MS = 150;
const EDGE_TOLERANCE_PX = 36;
const NEXT_SECTION_BUFFER_PX = 36;

function easeOutQuint(t: number): number {
  return 1 - Math.pow(1 - t, 5);
}

function getHeaderOffset(): number {
  const header = document.querySelector<HTMLElement>('[data-wrapped-theme] header');
  return header ? Math.ceil(header.offsetHeight) : 58;
}


/** Layout document top unaffected by reveal CSS transforms (translate3d/scale). */
function getLayoutTop(el: HTMLElement): number {
  let top = 0;
  let node: HTMLElement | null = el;
  while (node) {
    top += node.offsetTop;
    node = node.offsetParent instanceof HTMLElement ? node.offsetParent : null;
  }
  return top;
}
function getMountedChapters(): Array<{ id: MonographChapterId; el: HTMLElement }> {
  const list: Array<{ id: MonographChapterId; el: HTMLElement }> = [];
  for (const ch of MONOGRAPH_CHAPTERS) {
    const el = document.getElementById(ch.id);
    if (el) list.push({ id: ch.id, el });
  }
  return list;
}

function hasScrollableAncestor(target: EventTarget | null, deltaY: number): boolean {
  let node = target instanceof HTMLElement ? target : null;
  while (node && node !== document.body && node !== document.documentElement) {
    const style = window.getComputedStyle(node);
    const overflowY = style.overflowY;
    if ((overflowY === 'auto' || overflowY === 'scroll') && node.scrollHeight > node.clientHeight + 2) {
      if (deltaY > 0 && node.scrollTop + node.clientHeight < node.scrollHeight - 2) {
        return true;
      }
      if (deltaY < 0 && node.scrollTop > 2) {
        return true;
      }
    }
    node = node.parentElement;
  }
  return false;
}

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  return (
    tag === 'INPUT' ||
    tag === 'TEXTAREA' ||
    tag === 'SELECT' ||
    target.isContentEditable
  );
}

export function useDampedChapterPager({
  enabled,
  reducedMotion,
}: UseDampedChapterPagerOptions) {
  const rafRef = useRef<number>(0);
  const animatingRef = useRef<boolean>(false);
  const lockDirRef = useRef<number>(0);
  const cooldownUntilRef = useRef<number>(0);
  const lastWheelTsRef = useRef<number>(0);
  const lastAbsDeltaRef = useRef<number>(0);
  const accumDeltaRef = useRef<number>(0);

  const cancelAnimation = useCallback(() => {
    if (rafRef.current) {
      window.cancelAnimationFrame(rafRef.current);
      rafRef.current = 0;
    }
    animatingRef.current = false;
  }, []);

  const animateScrollTo = useCallback(
    (rawTargetY: number) => {
      if (typeof window === 'undefined') return;
      const maxScrollY = Math.max(0, document.documentElement.scrollHeight - window.innerHeight);
      const targetY = Math.max(0, Math.min(maxScrollY, Math.round(rawTargetY)));
      cancelAnimation();

      if (reducedMotion) {
        window.scrollTo({ top: targetY, behavior: 'auto' });
        return;
      }

      const startY = window.scrollY;
      const distance = targetY - startY;
      if (Math.abs(distance) < 2) {
        window.scrollTo({ top: targetY, behavior: 'auto' });
        return;
      }

      const duration = Math.max(
        480,
        Math.min(820, 560 + Math.abs(distance) * 0.22)
      );
      const startTs = window.performance.now();
      animatingRef.current = true;
      cooldownUntilRef.current = startTs + duration + 260;

      const step = (now: number) => {
        const elapsed = Math.max(0, now - startTs);
        const progress = Math.min(1, elapsed / duration);
        const eased = easeOutQuint(progress);
        window.scrollTo({ top: startY + distance * eased, behavior: 'auto' });
        if (progress < 1) {
          rafRef.current = window.requestAnimationFrame(step);
        } else {
          rafRef.current = 0;
          animatingRef.current = false;
          window.scrollTo({ top: targetY, behavior: 'auto' });
        }
      };

      rafRef.current = window.requestAnimationFrame(step);
    },
    [cancelAnimation, reducedMotion]
  );

  const scrollToChapter = useCallback(
    (id: MonographChapterId) => {
      if (typeof window === 'undefined') return;
      const el = document.getElementById(id);
      if (!el) return;
      if (id === 'act-cover') {
        animateScrollTo(0);
        return;
      }
      const headerOffset = getHeaderOffset();
      const targetY = getLayoutTop(el) - headerOffset;
      animateScrollTo(targetY);
    },
    [animateScrollTo]
  );

  useEffect(() => {
    return () => cancelAnimation();
  }, [cancelAnimation]);

  useEffect(() => {
    if (!enabled || reducedMotion || typeof window === 'undefined') {
      return;
    }

    const findCurrentChapterIndex = (
      chapters: Array<{ id: MonographChapterId; el: HTMLElement }>,
      headerOffset: number
    ): number => {
      let curIdx = 0;
      const probe = headerOffset + 56;
      for (let i = 0; i < chapters.length; i++) {
        const rect = chapters[i].el.getBoundingClientRect();
        if (rect.top <= probe) {
          curIdx = i;
        } else {
          break;
        }
      }
      return curIdx;
    };

    const tryStepChapter = (dir: 1 | -1): boolean => {
      const chapters = getMountedChapters();
      if (chapters.length < 2) return false;
      const headerOffset = getHeaderOffset();
      const curIdx = findCurrentChapterIndex(chapters, headerOffset);
      const curRect = chapters[curIdx].el.getBoundingClientRect();

      if (dir > 0) {
        if (curIdx >= chapters.length - 1) return false;
        const nextRect = chapters[curIdx + 1].el.getBoundingClientRect();
        const atBottom =
          curRect.bottom <= window.innerHeight + EDGE_TOLERANCE_PX ||
          nextRect.top <= window.innerHeight + NEXT_SECTION_BUFFER_PX;
        if (!atBottom) return false;
        lockDirRef.current = 1;
        scrollToChapter(chapters[curIdx + 1].id);
        return true;
      }

      if (curIdx <= 0) return false;
      const atTop = curRect.top >= headerOffset - EDGE_TOLERANCE_PX;
      if (!atTop) return false;
      lockDirRef.current = -1;
      scrollToChapter(chapters[curIdx - 1].id);
      return true;
    };

    const onWheel = (e: WheelEvent) => {
      if (e.ctrlKey || e.metaKey) return;
      if (window.innerWidth < 960) return;
      if (window.matchMedia?.('(pointer: coarse)').matches) return;
      if (Math.abs(e.deltaX) > Math.abs(e.deltaY)) return;
      if (e.deltaY === 0) return;
      if (hasScrollableAncestor(e.target, e.deltaY)) return;

      const now = window.performance.now();
      const dir: 1 | -1 = e.deltaY > 0 ? 1 : -1;
      const absDelta = Math.abs(e.deltaY);
      const dt = now - lastWheelTsRef.current;

      // Always absorb inertia while a damped transition is actively gliding
      if (animatingRef.current) {
        e.preventDefault();
        lastWheelTsRef.current = now;
        lastAbsDeltaRef.current = absDelta;
        return;
      }

      // Absorb trailing trackpad momentum from the gesture that just triggered a page turn
      const isTrailingInertia =
        now < cooldownUntilRef.current &&
        dir === lockDirRef.current &&
        dt < INERTIA_GAP_MS &&
        absDelta <= lastAbsDeltaRef.current + 10;

      lastWheelTsRef.current = now;
      lastAbsDeltaRef.current = absDelta;

      if (isTrailingInertia) {
        e.preventDefault();
        return;
      }

      if (dt > WHEEL_GESTURE_RESET_MS || Math.sign(accumDeltaRef.current) !== dir) {
        accumDeltaRef.current = 0;
      }
      accumDeltaRef.current += e.deltaY;

      if (Math.abs(accumDeltaRef.current) < WHEEL_TRIGGER_PX) {
        return;
      }

      if (tryStepChapter(dir)) {
        e.preventDefault();
        accumDeltaRef.current = 0;
      } else {
        accumDeltaRef.current = 0;
      }
    };

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
      if (isEditableTarget(e.target)) return;
      if (e.key === 'PageDown') {
        if (tryStepChapter(1)) {
          e.preventDefault();
        }
      } else if (e.key === 'PageUp') {
        if (tryStepChapter(-1)) {
          e.preventDefault();
        }
      }
    };

    const onTouchStart = () => {
      if (animatingRef.current) cancelAnimation();
    };

    const onMouseDown = (e: MouseEvent) => {
      // Cancel animation if user grabs the browser scrollbar thumb
      if (animatingRef.current && e.clientX >= document.documentElement.clientWidth) {
        cancelAnimation();
      }
    };

    window.addEventListener('wheel', onWheel, { passive: false });
    window.addEventListener('keydown', onKeyDown);
    window.addEventListener('touchstart', onTouchStart, { passive: true });
    window.addEventListener('mousedown', onMouseDown, { passive: true });

    return () => {
      window.removeEventListener('wheel', onWheel);
      window.removeEventListener('keydown', onKeyDown);
      window.removeEventListener('touchstart', onTouchStart);
      window.removeEventListener('mousedown', onMouseDown);
    };
  }, [cancelAnimation, enabled, reducedMotion, scrollToChapter]);

  return { scrollToChapter };
}
