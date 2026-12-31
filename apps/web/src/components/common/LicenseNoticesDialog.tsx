import { useEffect, useId, useRef, type RefObject } from 'react';
import { createPortal } from 'react-dom';
import licenseNotices from 'virtual:license-notices';
import { IconX } from '@/components/ui/icons';
import { appFooterLicenseText, useAppFooterLicenseLanguage } from '@/i18n/appFooterLicense';
import {
  acquireOverlayScrollLock,
  getOverlayFocusableElements,
  isTopmostModal,
  registerOpenModal,
} from '@/components/ui/overlayEscapeStack';
import styles from './LicenseNoticesDialog.module.scss';

export interface LicenseNoticesDialogProps {
  open: boolean;
  onClose: () => void;
  returnFocusRef?: RefObject<HTMLElement | null>;
}

export function LicenseNoticesDialog({ open, onClose, returnFocusRef }: LicenseNoticesDialogProps) {
  const titleId = useId();
  const language = useAppFooterLicenseLanguage();
  const dialogRef = useRef<HTMLDivElement | null>(null);
  const closeButtonRef = useRef<HTMLButtonElement | null>(null);
  const onCloseRef = useRef(onClose);

  useEffect(() => {
    onCloseRef.current = onClose;
  }, [onClose]);

  useEffect(() => {
    if (!open || typeof document === 'undefined') return;
    const previouslyFocused =
      typeof HTMLElement !== 'undefined' && document.activeElement instanceof HTMLElement
        ? document.activeElement
        : null;
    const unregister = registerOpenModal();
    const releaseScrollLock = acquireOverlayScrollLock('modal');
    closeButtonRef.current?.focus();

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && isTopmostModal(unregister.token)) {
        event.preventDefault();
        event.stopPropagation();
        onCloseRef.current();
        return;
      }
      if (event.key !== 'Tab' || !isTopmostModal(unregister.token)) return;
      const focusable = getOverlayFocusableElements(dialogRef.current);
      if (focusable.length === 0) {
        event.preventDefault();
        dialogRef.current?.focus();
        return;
      }
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      const active = document.activeElement as HTMLElement | null;
      const isInsideDialog =
        active !== null &&
        (active === dialogRef.current ||
          focusable.includes(active) ||
          Boolean(
            typeof dialogRef.current?.contains === 'function' && dialogRef.current.contains(active)
          ));

      if (event.shiftKey) {
        if (!isInsideDialog || active === first || active === dialogRef.current) {
          event.preventDefault();
          last.focus();
        }
        return;
      }

      if (!isInsideDialog || active === last) {
        event.preventDefault();
        first.focus();
      }
    };

    document.addEventListener('keydown', handleKeyDown, true);
    return () => {
      document.removeEventListener('keydown', handleKeyDown, true);
      releaseScrollLock();
      unregister();
      const fallback = returnFocusRef?.current;
      const restoreTarget =
        previouslyFocused && previouslyFocused.isConnected !== false && previouslyFocused !== document.body
          ? previouslyFocused
          : fallback && fallback.isConnected !== false && fallback !== document.body
            ? fallback
            : null;
      restoreTarget?.focus();
    };
  }, [open, returnFocusRef]);

  if (!open || typeof document === 'undefined') return null;

  const closeLabel = appFooterLicenseText('close', undefined, language);

  return createPortal(
    <div className={styles.layer}>
      <button
        type="button"
        className={styles.backdrop}
        aria-label={closeLabel}
        tabIndex={-1}
        data-testid="license-notices-backdrop"
        onClick={onClose}
      />
      <div
        ref={dialogRef}
        className={styles.dialog}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
        data-testid="license-notices-dialog"
      >
        <header className={styles.header}>
          <h2 id={titleId}>{appFooterLicenseText('title', undefined, language)}</h2>
          <button
            ref={closeButtonRef}
            type="button"
            className={styles.close}
            onClick={onClose}
            aria-label={closeLabel}
            data-testid="license-notices-close"
          >
            <IconX size={18} />
          </button>
        </header>
        <div className={styles.body}>
          <p className={styles.intro}>{appFooterLicenseText('intro', undefined, language)}</p>
          <section className={styles.section} aria-labelledby={`${titleId}-cpamp`}>
            <h3 id={`${titleId}-cpamp`}>
              {appFooterLicenseText('cpampHeading', undefined, language)}
            </h3>
            <pre className={styles.licenseText}>{licenseNotices.license}</pre>
          </section>
          <section
            className={styles.section}
            aria-labelledby={`${titleId}-bundled-sources`}
            data-testid="license-bundled-sources-section"
          >
            <h3 id={`${titleId}-bundled-sources`} className={styles.sectionHeading}>
              {appFooterLicenseText(
                'bundledSourcesHeading',
                { count: licenseNotices.bundledSources.length },
                language
              )}
            </h3>
            {licenseNotices.bundledSources.map((source) => (
              <details key={`${source.name}@${source.version}`} className={styles.package}>
                <summary className={styles.packageSummary}>
                  <span className={styles.packageName}>
                    {source.name}@{source.version}
                  </span>
                  <span className={styles.packageLicense}>
                    {appFooterLicenseText('licenseExpression', undefined, language)}:{' '}
                    {source.licenseExpression}
                  </span>
                </summary>
                <div className={styles.packageBody}>
                  {source.files.map((file) => (
                    <div key={file.path}>
                      {source.files.length > 1 ? (
                        <div className={styles.filePath}>{file.path}</div>
                      ) : null}
                      <pre className={styles.licenseText}>
                        {licenseNotices.texts[file.textIndex]}
                      </pre>
                    </div>
                  ))}
                </div>
              </details>
            ))}
          </section>
          <section
            className={styles.section}
            aria-labelledby={`${titleId}-trademarks`}
            data-testid="license-trademarks-section"
          >
            <h3 id={`${titleId}-trademarks`}>
              {appFooterLicenseText('trademarkHeading', undefined, language)}
            </h3>
            {licenseNotices.trademarkNotices.map((notice) => (
              <pre
                key={notice.sourceKey ?? notice.path}
                className={styles.licenseText}
                data-testid="license-trademark-notice"
              >
                {licenseNotices.texts[notice.textIndex]}
              </pre>
            ))}
          </section>
          <section className={styles.section} aria-labelledby={`${titleId}-third-party`}>
            <h3 id={`${titleId}-third-party`} className={styles.sectionHeading}>
              {appFooterLicenseText(
                'thirdPartyHeading',
                { count: licenseNotices.packages.length },
                language
              )}
            </h3>
            {licenseNotices.packages.map((dependency) => (
              <details key={`${dependency.name}@${dependency.version}`} className={styles.package}>
                <summary className={styles.packageSummary}>
                  <span className={styles.packageName}>
                    {dependency.name}@{dependency.version}
                  </span>
                  <span className={styles.packageLicense}>
                    {appFooterLicenseText('licenseExpression', undefined, language)}:{' '}
                    {dependency.licenseExpression}
                  </span>
                </summary>
                <div className={styles.packageBody}>
                  {dependency.files.map((file) => (
                    <div key={file.path}>
                      {dependency.files.length > 1 ? (
                        <div className={styles.filePath}>{file.path}</div>
                      ) : null}
                      <pre className={styles.licenseText}>
                        {licenseNotices.texts[file.textIndex]}
                      </pre>
                    </div>
                  ))}
                </div>
              </details>
            ))}
          </section>
        </div>
      </div>
    </div>,
    document.body
  );
}

export default LicenseNoticesDialog;
