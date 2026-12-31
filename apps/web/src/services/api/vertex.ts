/**
 * Vertex credential import API
 */

import { createScopedApiRequestConfig, type ApiClientRequestScope } from './client';
import { v8FirstPostForm } from './v8Fallback';

export interface VertexImportResponse {
  status: 'ok';
  project_id?: string;
  email?: string;
  location?: string;
  'auth-file'?: string;
  auth_file?: string;
}

export const vertexApi = {
  importCredential: (
    file: File,
    location?: string,
    requestScope?: ApiClientRequestScope,
    signal?: AbortSignal
  ) => {
    const formData = new FormData();
    formData.append('file', file);
    if (location) {
      formData.append('location', location);
    }
    const config =
      requestScope || signal
        ? {
            ...(requestScope ? createScopedApiRequestConfig(requestScope) : {}),
            ...(signal ? { signal } : {}),
          }
        : undefined;
    return v8FirstPostForm<VertexImportResponse>(
      '/oauth/import?provider=vertex',
      '/vertex/import',
      formData,
      config
    );
  },
};
