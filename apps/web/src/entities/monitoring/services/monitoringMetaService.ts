import { authFilesApi } from '@/services/api/authFiles';
import { v8FirstGet } from '@/services/api/v8Fallback';
import i18n from '@/i18n';
import type { Config } from '@/types/config';
import { isRecord } from '../model/base';
import { normalizeOpenAIChannel } from '../model/authMeta';
import type { MonitoringChannelMeta, MonitoringMetaPayload } from '../model/types';

const loadChannels = async (): Promise<unknown[]> => {
  const payload = await v8FirstGet<unknown>(
    '/config/api-keys/openai-compatibility',
    '/openai-compatibility',
    undefined,
    { isConfigLeaf: true, omittedConfigLeafValue: [] }
  );
  if (Array.isArray(payload)) return payload;
  if (isRecord(payload) && !payload.error) {
    const entries = payload['openai-compatibility'] ?? payload.items ?? payload.data;
    if (Array.isArray(entries)) return entries;
  }
  throw new Error('Invalid channel response');
};

export const loadMonitoringMetaPayload = async (
  config: Config | null | undefined
): Promise<MonitoringMetaPayload> => {
  const [authResult, channelResult] = await Promise.allSettled([
    authFilesApi.list(),
    loadChannels(),
  ]);

  const authFiles =
    authResult.status === 'fulfilled' && Array.isArray(authResult.value.files)
      ? authResult.value.files
      : [];
  const authFilesLoaded =
    authResult.status === 'fulfilled' && Array.isArray(authResult.value.files);

  const channelsLoaded = channelResult.status === 'fulfilled';
  const entries = channelsLoaded ? channelResult.value : config?.openaiCompatibility ?? [];
  const channels = entries
    .map(normalizeOpenAIChannel)
    .filter((channel): channel is MonitoringChannelMeta => channel !== null);

  const error =
    authResult.status === 'rejected'
      ? authResult.reason instanceof Error
        ? authResult.reason.message
        : String(authResult.reason)
      : channelsLoaded
        ? ''
        : i18n.t('notification.channels_unavailable');

  return { authFiles, authFilesLoaded, channels, channelsLoaded, error };
};
