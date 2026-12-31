/**
 * 配置文件相关 API（/config.yaml）
 */

import { apiClient } from './client';
import { runV8WithFallback, v8FirstPut, withV8RequestConfig } from './v8Fallback';

export const configFileApi = {
  async fetchConfigYaml(): Promise<string> {
    const response = await runV8WithFallback({
      v8: () =>
        apiClient.getRaw(
          '/config.yaml',
          withV8RequestConfig({
            responseType: 'text',
            headers: { Accept: 'application/yaml, text/yaml, text/plain' },
          })
        ),
      v0: () =>
        apiClient.getRaw('/config.yaml', {
          responseType: 'text',
          headers: { Accept: 'application/yaml, text/yaml, text/plain' },
        }),
    });
    const data: unknown = response.data;
    if (typeof data === 'string') return data;
    if (data === undefined || data === null) return '';
    return String(data);
  },

  async saveConfigYaml(content: string): Promise<void> {
    await v8FirstPut('/config.yaml', '/config.yaml', content, content, {
      headers: {
        'Content-Type': 'application/yaml',
        Accept: 'application/json, text/plain, */*',
      },
    });
  },
};
