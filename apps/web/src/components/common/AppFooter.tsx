import {
  Component,
  useCallback,
  useEffect,
  useRef,
  useState,
  type ComponentType,
  type ReactNode,
} from 'react';
import {
  APP_AUTHOR_URL,
  APP_REPOSITORY_URL,
  resolveAppFooterVersion,
} from './appFooterMeta';
import {
  appFooterLicenseText,
  useAppFooterLicenseLanguage,
} from '@/i18n/appFooterLicense';
import type { LicenseNoticesDialogProps } from './LicenseNoticesDialog';
import styles from './AppFooter.module.scss';

// Lazy-load the offline notice dialog so Full Web bootstrap does not ship the
// third-party notice table in its initial chunk. Panel Lite disables code
// splitting and inlines this module directly into management.html.
//
// The load is retryable for non-cached failures: `React.lazy()` caches a
// rejected promise forever, which would leave the trigger permanently dead
// after a transient chunk load failure. Calling `import('./LicenseNoticesDialog')`
// from the click handler lets render-time failures and browsers that do not
// cache rejected module requests recover on the next click. Browsers such as
// Chromium cache rejected dynamic `import()` URLs in the document's ES Module
// Map, so persistent chunk-load failures cannot be retried in place; after
// repeated failures the footer offers an explicit page reload. The static
// literal specifier keeps Vite/Rolldown splitting `LicenseNoticesDialog.tsx`
// into its own manifest entry.
// Static import cannot be used: this is the code-splitting boundary the
// Full Web bootstrap budget and Panel Lite single-file build depend on.
type LicenseNoticesDialogComponent = ComponentType<LicenseNoticesDialogProps>;

let resolvedDialogModule: LicenseNoticesDialogComponent | undefined;

const loadLicenseNoticesDialog = async (): Promise<LicenseNoticesDialogComponent> => {
  if (resolvedDialogModule) return resolvedDialogModule;
  const module = await import('./LicenseNoticesDialog');
  resolvedDialogModule = module.default ?? module.LicenseNoticesDialog;
  return resolvedDialogModule;
};

interface LicenseDialogErrorBoundaryProps {
  onError: () => void;
  children: ReactNode;
}

class LicenseDialogErrorBoundary extends Component<
  LicenseDialogErrorBoundaryProps,
  { hasError: boolean }
> {
  state = { hasError: false };

  static getDerivedStateFromError(): { hasError: boolean } {
    return { hasError: true };
  }

  componentDidCatch(): void {
    this.props.onError();
  }

  render(): ReactNode {
    return this.state.hasError ? null : this.props.children;
  }
}

export interface AppFooterProps {
  version?: string;
  compact?: boolean;
  className?: string;
}

export function AppFooter({ version, compact = false, className = '' }: AppFooterProps) {
  const [licenseOpen, setLicenseOpen] = useState(false);
  const [dialogComponent, setDialogComponent] = useState<LicenseNoticesDialogComponent | null>(
    null
  );
  const [loadError, setLoadError] = useState<'transient' | 'persistent' | null>(null);
  const [loading, setLoading] = useState(false);
  const loadInFlightRef = useRef(false);
  const failureCountRef = useRef(0);
  const mountedRef = useRef(true);
  const triggerRef = useRef<HTMLButtonElement | null>(null);
  const language = useAppFooterLicenseLanguage();
  const rawVersion =
    version ?? (typeof __APP_VERSION__ !== 'undefined' ? __APP_VERSION__ : undefined);
  const versionMeta = resolveAppFooterVersion(rawVersion);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const handleClose = useCallback(() => {
    setLicenseOpen(false);
    if (typeof document === 'undefined' || typeof queueMicrotask !== 'function') return;
    queueMicrotask(() => {
      if (typeof document === 'undefined') return;
      const active = document.activeElement;
      const focusLost =
        !active ||
        active === document.body ||
        active.isConnected === false;
      const trigger = triggerRef.current;
      if (focusLost && trigger && trigger.isConnected !== false) {
        trigger.focus();
      }
    });
  }, []);

  const handleReload = useCallback(() => {
    if (typeof window !== 'undefined') {
      window.location.reload();
    }
  }, []);

  const handleOpenLicense = useCallback(() => {
    if (loadInFlightRef.current) return;
    if (dialogComponent) {
      failureCountRef.current = 0;
      setLoadError(null);
      setLicenseOpen(true);
      return;
    }
    loadInFlightRef.current = true;
    setLoading(true);
    loadLicenseNoticesDialog()
      .then((component) => {
        if (!mountedRef.current) return;
        failureCountRef.current = 0;
        setLoadError(null);
        setDialogComponent(() => component);
        setLicenseOpen(true);
      })
      .catch(() => {
        if (!mountedRef.current) return;
        // Surface accessible inline feedback without crashing the page; the
        // user can retry via the trigger or retry button, or reload if a
        // rejected module promise stays cached in the browser.
        failureCountRef.current += 1;
        setLoadError(failureCountRef.current >= 2 ? 'persistent' : 'transient');
      })
      .finally(() => {
        loadInFlightRef.current = false;
        if (mountedRef.current) {
          setLoading(false);
        }
      });
  }, [dialogComponent]);

  const handleDialogError = useCallback(() => {
    // Drop the cached component so a render-time failure can also be retried.
    resolvedDialogModule = undefined;
    failureCountRef.current += 1;
    setLoadError(failureCountRef.current >= 2 ? 'persistent' : 'transient');
    setDialogComponent(null);
    setLicenseOpen(false);
  }, []);

  const Dialog = dialogComponent;

  return (
    <footer
      className={[styles.footer, compact ? styles.compact : '', className].filter(Boolean).join(' ')}
      data-testid="app-footer"
    >
      <p className={styles.text}>
        <a
          className={styles.link}
          href={APP_REPOSITORY_URL}
          target="_blank"
          rel="noopener noreferrer"
        >
          CPAMP
        </a>
        {' '}
        <a
          className={styles.link}
          href={versionMeta.href}
          target="_blank"
          rel="noopener noreferrer"
          title={versionMeta.title}
        >
          {versionMeta.label}
        </a>
        {' '}
        <span>Designed by</span>
        {' '}
        <a
          className={styles.link}
          href={APP_AUTHOR_URL}
          target="_blank"
          rel="noopener noreferrer"
        >
          Seakee
        </a>
        {' '}
        <button
          ref={triggerRef}
          type="button"
          className={`${styles.link} ${styles.licenseTrigger}`}
          aria-haspopup="dialog"
          aria-expanded={licenseOpen}
          aria-busy={loading || undefined}
          data-testid="license-notices-trigger"
          onClick={handleOpenLicense}
        >
          {appFooterLicenseText('trigger', undefined, language)}
        </button>
      </p>
      {loadError ? (
        <div className={styles.errorBanner} role="alert" data-testid="license-notices-error">
          <span>
            {appFooterLicenseText(
              loadError === 'persistent' ? 'loadFailedReload' : 'loadFailed',
              undefined,
              language
            )}
          </span>
          <button
            type="button"
            className={styles.retryButton}
            data-testid="license-notices-retry"
            onClick={handleOpenLicense}
            aria-busy={loading || undefined}
          >
            {appFooterLicenseText('retry', undefined, language)}
          </button>
          {loadError === 'persistent' ? (
            <button
              type="button"
              className={styles.retryButton}
              data-testid="license-notices-reload"
              onClick={handleReload}
            >
              {appFooterLicenseText('reload', undefined, language)}
            </button>
          ) : null}
        </div>
      ) : null}
      {licenseOpen && Dialog ? (
        <LicenseDialogErrorBoundary onError={handleDialogError}>
          <Dialog open={licenseOpen} onClose={handleClose} returnFocusRef={triggerRef} />
        </LicenseDialogErrorBoundary>
      ) : null}
    </footer>
  );
}
