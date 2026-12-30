import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { MONOGRAPH_CHAPTERS, type MonographChapterId } from '../model/scenes';
import styles from '../WrappedPage.module.scss';

export interface ChapterRailProps {
  onSelectChapter: (id: MonographChapterId) => void;
  reducedMotion?: boolean;
}

export function ChapterRail({ onSelectChapter, reducedMotion = false }: ChapterRailProps) {
  const { t } = useTranslation();
  const [activeId, setActiveId] = useState<MonographChapterId>('act-cover');
  useEffect(() => {
    const computeClosest = () => {
      const targetY = window.innerHeight * 0.42;
      let bestId: MonographChapterId = 'act-cover';
      let bestDist = Infinity;
      for (const ch of MONOGRAPH_CHAPTERS) {
        const el = document.getElementById(ch.id);
        if (!el) continue;
        const rect = el.getBoundingClientRect();
        const dist = Math.max(rect.top - targetY, targetY - rect.bottom, 0);
        if (dist < bestDist) {
          bestDist = dist;
          bestId = ch.id;
        }
      }
      setActiveId(bestId);
    };

    let rafId = 0;
    const onScroll = () => {
      if (rafId) return;
      rafId = window.requestAnimationFrame(() => {
        rafId = 0;
        computeClosest();
      });
    };

    computeClosest();
    window.addEventListener('scroll', onScroll, { passive: true });
    window.addEventListener('resize', onScroll, { passive: true });
    return () => {
      if (rafId) window.cancelAnimationFrame(rafId);
      window.removeEventListener('scroll', onScroll);
      window.removeEventListener('resize', onScroll);
    };
  }, []);
  const activeIndex = Math.max(
    0,
    MONOGRAPH_CHAPTERS.findIndex((ch) => ch.id === activeId)
  );

  return (
    <nav className={styles.chapterRail} aria-label={t('wrapped.chapter_nav_label')}>
      <span
        className={styles.railIndicator}
        aria-hidden="true"
        style={{
          transform: `translateY(${activeIndex * 34}px)`,
          transition: reducedMotion ? 'none' : undefined,
        }}
      />
      {MONOGRAPH_CHAPTERS.map((ch) => {
        const label = `${ch.code} · ${t(ch.labelKey)}`;
        const isActive = activeId === ch.id;
        return (
          <button
            key={ch.id}
            type="button"
            className={`${styles.railDot} ${isActive ? styles.railDotActive : ''}`}
            aria-label={label}
            aria-current={isActive ? 'location' : undefined}
            onClick={() => onSelectChapter(ch.id)}
          >
            <span className={styles.railTip}>{label}</span>
          </button>
        );
      })}
    </nav>
  );
}
