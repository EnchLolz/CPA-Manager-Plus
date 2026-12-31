import type { KeyboardEvent, MouseEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { IconExternalLink } from '@/components/ui/icons';
import {
  parseTrustedAntigravityActionUrl,
  type AntigravityErrorActionLink,
} from '@/utils/antigravityErrorLinks';
import styles from './ErrorActionLink.module.scss';

export interface ErrorActionLinkProps {
  link: AntigravityErrorActionLink | null | undefined;
  variant?: 'inline' | 'banner' | 'tooltip';
  label?: string;
  className?: string;
  dataTestId?: string;
}

export function ErrorActionLink({
  link,
  variant = 'inline',
  label,
  className = '',
  dataTestId,
}: ErrorActionLinkProps) {
  const { t } = useTranslation();

  if (!link) return null;
  const safeHref = parseTrustedAntigravityActionUrl(link.url, link.kind);
  if (!safeHref) return null;

  const resolvedLabel =
    label?.trim() ||
    (link.kind === 'appeal'
      ? t('antigravity_quota.open_appeal_link', { defaultValue: '打开申诉链接' })
      : t('antigravity_quota.open_verification_link', { defaultValue: '打开验证链接' }));

  const handleClick = (event: MouseEvent<HTMLAnchorElement>) => {
    event.stopPropagation();
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLAnchorElement>) => {
    if (event.key === 'Enter' || event.key === ' ') {
      event.stopPropagation();
    }
  };

  const classes = [styles.actionLink, styles[variant], className].filter(Boolean).join(' ');

  return (
    <a
      href={safeHref}
      target="_blank"
      rel="noopener noreferrer"
      className={classes}
      onClick={handleClick}
      onKeyDown={handleKeyDown}
      data-error-action-link={link.kind}
      data-testid={dataTestId}
    >
      <span>{resolvedLabel}</span>
      <IconExternalLink size={12} className={styles.icon} aria-hidden="true" />
    </a>
  );
}
