interface PluginHostBridgeCleanupHotData {
  listeners?: Set<() => void>;
}

const hotData = (import.meta.hot?.data ?? undefined) as
  | PluginHostBridgeCleanupHotData
  | undefined;

const cleanupListeners: Set<() => void> = hotData?.listeners ?? new Set<() => void>();

export function registerPluginHostBridgeCleanupListener(listener: () => void): () => void {
  cleanupListeners.add(listener);
  return () => {
    cleanupListeners.delete(listener);
  };
}

export function notifyPluginHostBridgeCleanup(): void {
  if (cleanupListeners.size === 0) return;
  for (const listener of Array.from(cleanupListeners)) {
    try {
      listener();
    } catch {
      // Continue notifying remaining cleanup listeners if one throws.
    }
  }
}

if (import.meta.hot) {
  import.meta.hot.dispose((data) => {
    (data as PluginHostBridgeCleanupHotData).listeners = cleanupListeners;
  });
}
