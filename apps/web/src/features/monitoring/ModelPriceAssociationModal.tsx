import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/Button';
import { EmptyState } from '@/components/ui/EmptyState';
import { Input } from '@/components/ui/Input';
import { Modal } from '@/components/ui/Modal';
import { IconSearch } from '@/components/ui/icons';
import { usageServiceApi, type ModelPriceSyncCandidate } from '@/services/api/usageService';
import type { ModelPrice } from '@/utils/usage';
import { formatPriceUnit } from './model/modelPricesPageModel';
import styles from './ModelPricesPage.module.scss';

type Props = {
  base: string;
  managementKey?: string;
  model: string;
  price: ModelPrice;
  busy: boolean;
  lookupNonce?: number;
  onClose: () => void;
  onSave: (price: ModelPrice) => void;
};

export function ModelPriceAssociationModal({
  base,
  managementKey,
  model,
  price,
  busy,
  lookupNonce = 0,
  onClose,
  onSave,
}: Props) {
  const { t } = useTranslation();
  const [search, setSearch] = useState('');
  const [request, setRequest] = useState({ query: '', nonce: lookupNonce });
  const [snapshot, setSnapshot] = useState<{
    requestKey: string;
    candidates?: ModelPriceSyncCandidate[];
  }>();
  const [selection, setSelection] = useState<{ requestKey: string; id: string }>({
    requestKey: '',
    id: '',
  });
  const requestKey = `${request.query}\0${request.nonce}\0${lookupNonce}`;
  const selectedId = selection.requestKey === requestKey ? selection.id : '';
  const current = snapshot?.requestKey === requestKey ? snapshot : undefined;
  const selected = current?.candidates?.find((candidate) => candidate.sourceModelId === selectedId);
  const pending = !current;

  useEffect(() => {
    const controller = new AbortController();
    void usageServiceApi
      .lookupModelPriceCandidates(base, model, request.query, managementKey, controller.signal)
      .then(
        (result) => {
          if (!controller.signal.aborted) setSnapshot({ requestKey, candidates: result.candidates });
        },
        () => {
          if (!controller.signal.aborted) setSnapshot({ requestKey });
        }
      );
    return () => controller.abort();
  }, [base, managementKey, model, request.query, requestKey]);

  return (
    <Modal
      open
      title={t('model_prices.reassociate')}
      onClose={onClose}
      closeDisabled={busy}
      footer={(
        <>
          {price.associationMode === 'pinned' && (
            <Button size="sm" variant="secondary" disabled={busy} onClick={() => onSave({ ...price, associationMode: 'auto' })}>
              {t('model_prices.association_auto')}
            </Button>
          )}
          <Button size="sm" disabled={busy} variant="ghost" onClick={onClose}>{t('common.cancel')}</Button>
          <Button size="sm" disabled={!selected || busy} onClick={() => {
            if (selected) onSave({ ...selected.price, associationMode: 'pinned' });
          }}>{t('common.save')}</Button>
        </>
      )}
    >
      <div className={styles.associationBody}>
        <p>
          <strong className={styles.associationIdentity}>{model}</strong>
          {price.sourceModelId && <> · <span className={styles.associationIdentity}>{price.sourceModelId}</span></>}
        </p>
        <p>{t('model_prices.association_hint')}</p>
        <form className={styles.associationSearch} onSubmit={(event) => {
          event.preventDefault();
          setRequest((prev) => ({ query: search.trim(), nonce: prev.nonce + 1 }));
        }}>
          <Input
            value={search}
            type="search"
            onChange={(event) => setSearch(event.target.value)}
            aria-label={t('model_prices.association_search')}
            placeholder={t('model_prices.association_search')}
            disabled={busy}
          />
          <Button type="submit" size="sm" variant="secondary" disabled={busy} aria-label={t('model_prices.association_search')}>
            <IconSearch size={16} />
          </Button>
        </form>
        <div className={styles.associationResults} aria-busy={pending}>
          {pending ? <p role="status">{t('common.loading')}</p> : !current?.candidates ? (
            <p role="alert">{t('model_prices.association_lookup_failed')}</p>
          ) : current.candidates.length === 0 ? (
            <EmptyState variant="inline" title={t('model_prices.association_empty')} />
          ) : (
            <div className={styles.associationOptions}>
              <label htmlFor="model-price-association-candidate">{t('model_prices.candidate_select')}</label>
              <select
                id="model-price-association-candidate"
                value={selectedId}
                disabled={busy}
                onChange={(event) => setSelection({ requestKey, id: event.target.value })}
              >
                <option value="" disabled>{t('model_prices.candidate_select')}</option>
                {current.candidates.map((candidate) => (
                  <option value={candidate.sourceModelId} key={candidate.sourceModelId}>{candidate.sourceModelId}</option>
                ))}
              </select>
              {selected && (
                <p>
                  {t('usage_stats.model_price_prompt')}:{' '}
                  {selected.price.promptConfigured || Number(selected.price.prompt) > 0
                    ? formatPriceUnit(selected.price.prompt)
                    : '--'}{' '}
                  · {t('usage_stats.model_price_completion')}:{' '}
                  {selected.price.completionConfigured || Number(selected.price.completion) > 0
                    ? formatPriceUnit(selected.price.completion)
                    : '--'}
                </p>
              )}
            </div>
          )}
        </div>
      </div>
    </Modal>
  );
}
