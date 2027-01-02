import { useCallback, useLayoutEffect, useState } from 'react';
import { usePluginCatalogStore } from '@/stores';
import type { PluginOperationResult } from './pluginOperationResult';

// The receipt is historical. Only a later completed catalog read can
// replace the runtime column, never an invalidation or a failed refresh.
export function usePluginOperationResult() {
  const [result, setResult] = useState<PluginOperationResult | null>(null);
  const publish = useCallback((next: PluginOperationResult | null) => {
    setResult(
      next && { ...next, catalogRevision: usePluginCatalogStore.getState().catalogRevision }
    );
  }, []);

  useLayoutEffect(
    () =>
      usePluginCatalogStore.subscribe((latest) => {
        if (latest.status !== 'loaded') return;
        const revision = latest.catalogRevision;
        setResult((last) =>
          last && revision > (last.catalogRevision ?? revision)
            ? {
                ...last,
                catalogRevision: revision,
                runtime: {
                  pluginsEnabled: latest.pluginsEnabled,
                  pluginsDir: latest.pluginsDir ?? '',
                  plugins: latest.plugins,
                  unavailable: latest.listUnavailable,
                },
              }
            : last
        );
      }),
    []
  );

  return [result, publish] as const;
}

// Listen synchronously so a revoke and restore batched into one render
// cannot revalidate a confirmation or a pending write from the old session.
export function usePluginCatalogRevocation(clear: () => void) {
  useLayoutEffect(
    () =>
      usePluginCatalogStore.subscribe((next, previous) => {
        if (next.status === 'revoked' && previous.status !== 'revoked') clear();
      }),
    [clear]
  );
}
