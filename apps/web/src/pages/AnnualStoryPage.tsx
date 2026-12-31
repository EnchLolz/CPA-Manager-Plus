import { Suspense, lazy } from 'react';
import { SplashScreen } from '@/components/common/SplashScreen';

const LazyAnnualStoryPage = __PANEL_LITE__
  ? null
  : lazy(() => import('@/features/wrapped/story/AnnualStoryPage'));

export function AnnualStoryPage() {
  if (!LazyAnnualStoryPage) return null;
  return (
    <Suspense fallback={<SplashScreen />}>
      <LazyAnnualStoryPage />
    </Suspense>
  );
}
