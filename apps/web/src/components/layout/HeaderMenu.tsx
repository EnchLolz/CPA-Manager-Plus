/** Personal fork: theme, language, yearly story and sign-out behind one header button. */
import { useEffect, useId, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ANNUAL_STORY_FEATURED_YEAR } from '@/components/common/annualStoryPolicy';
import { Button } from '@/components/ui/Button';
import { IconSettings } from '@/components/ui/icons';
import { useLanguageStore, useThemeStore } from '@/stores';
import type { Theme } from '@/types';
import { LANGUAGE_LABEL_KEYS, LANGUAGE_ORDER } from '@/utils/constants';
import { isSupportedLanguage } from '@/utils/language';
import styles from './HeaderMenu.module.scss';

const THEMES: Array<{ key: Theme; labelKey: string }> = [
  { key: 'auto', labelKey: 'theme.auto' },
  { key: 'white', labelKey: 'theme.white' },
  { key: 'dark', labelKey: 'theme.dark' },
];

export function HeaderMenu({
  onLogout,
  onOpenStory,
  logoutDisabled = false,
}: {
  onLogout: () => void;
  /** Opens upstream's year in review, when the manager has data for it. */
  onOpenStory?: () => void;
  logoutDisabled?: boolean;
}) {
  const { t } = useTranslation();
  const theme = useThemeStore((state) => state.theme);
  const setTheme = useThemeStore((state) => state.setTheme);
  const language = useLanguageStore((state) => state.language);
  const setLanguage = useLanguageStore((state) => state.setLanguage);
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement | null>(null);
  const panelId = useId();
  const title = t('common.settings', { defaultValue: 'Settings' });

  useEffect(() => {
    if (!open) return;
    const handlePointerDown = (event: MouseEvent) => {
      if (!rootRef.current?.contains(event.target as Node)) setOpen(false);
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      setOpen(false);
      rootRef.current?.querySelector('button')?.focus();
    };
    document.addEventListener('mousedown', handlePointerDown);
    document.addEventListener('keydown', handleKeyDown);
    return () => {
      document.removeEventListener('mousedown', handlePointerDown);
      document.removeEventListener('keydown', handleKeyDown);
    };
  }, [open]);

  return (
    <div className={styles.root} ref={rootRef}>
      <Button
        variant="ghost"
        size="sm"
        onClick={() => setOpen((value) => !value)}
        title={title}
        aria-label={title}
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
      >
        <IconSettings size={16} />
      </Button>
      {open && (
        <div id={panelId} className={styles.panel} role="group" aria-label={title}>
          <div className={styles.themes} role="group" aria-label={t('theme.switch')}>
            {THEMES.map((option) => (
              <button
                key={option.key}
                type="button"
                aria-pressed={theme === option.key}
                onClick={() => setTheme(option.key)}
              >
                {t(option.labelKey)}
              </button>
            ))}
          </div>
          <select
            className={styles.language}
            aria-label={t('language.switch')}
            value={language}
            onChange={(event) => {
              if (isSupportedLanguage(event.target.value)) setLanguage(event.target.value);
            }}
          >
            {LANGUAGE_ORDER.map((key) => (
              <option key={key} value={key}>
                {t(LANGUAGE_LABEL_KEYS[key])}
              </option>
            ))}
          </select>
          {onOpenStory && (
            <button
              type="button"
              className={styles.item}
              onClick={() => {
                setOpen(false);
                onOpenStory();
              }}
            >
              {t('wrapped.story_topbar_label', { year: ANNUAL_STORY_FEATURED_YEAR })}
            </button>
          )}
          <button
            type="button"
            className={styles.item}
            disabled={logoutDisabled}
            onClick={onLogout}
          >
            {t('header.logout')}
          </button>
        </div>
      )}
    </div>
  );
}
