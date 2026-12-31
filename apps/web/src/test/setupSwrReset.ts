import { afterEach } from 'vitest';
import { clearSwrCache } from '@/services/cache/swrCache';

afterEach(() => {
  clearSwrCache();
});
