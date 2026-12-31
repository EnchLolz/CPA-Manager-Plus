import { useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import { fullWebI18n } from '../i18n/fullweb';

// Keep document.title synchronized with the i18n consoleTitle key ("CPAMP" across
// all locales) even as the shell switches language without remounting.
export function useConsoleDocumentTitle() {
  const { t } = useTranslation(undefined, { i18n: fullWebI18n, useSuspense: false });
  const title = t('consoleTitle');
  useEffect(() => {
    document.title = title;
  }, [title]);
}
