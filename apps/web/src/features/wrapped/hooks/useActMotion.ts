import { useEffect, useRef, useState } from 'react';

/** Once content is visible, never collapse it again after a motion setting change. */
export function useActReveal(reducedMotion: boolean) {
  const ref = useRef<HTMLElement>(null);
  const [revealed, setRevealed] = useState(
    () => reducedMotion || typeof IntersectionObserver === 'undefined'
  );
  if (reducedMotion && !revealed) setRevealed(true);

  useEffect(() => {
    const section = ref.current;
    if (!section || revealed) return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          observer.disconnect();
          setRevealed(true);
        }
      },
      { rootMargin: '0px 0px -6% 0px', threshold: 0.04 }
    );
    observer.observe(section);
    return () => observer.disconnect();
  }, [revealed]);

  return { ref, revealed };
}

/** Animate an initial figure once; disabling motion settles it permanently. */
export function useOnceCountUp(ready: boolean, skip: boolean, duration: number) {
  const [progress, setProgress] = useState<number | null>(skip ? 1 : null);
  if (skip && progress !== 1) setProgress(1);
  const settled = skip || progress === 1;

  useEffect(() => {
    if (!ready || settled) return;
    let frame = 0;
    const start = window.performance.now();
    const tick = (now: number) => {
      const linear = Math.max(0, Math.min(1, (now - start) / duration));
      if (linear > 0) setProgress(1 - (1 - linear) ** 4);
      if (linear < 1) frame = window.requestAnimationFrame(tick);
    };
    frame = window.requestAnimationFrame(tick);
    return () => window.cancelAnimationFrame(frame);
  }, [duration, ready, settled]);

  return settled ? 1 : progress;
}
