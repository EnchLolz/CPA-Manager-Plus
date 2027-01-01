import { Suspense, lazy } from 'react';
import { SplashScreen } from '@/components/common/SplashScreen';

const LazyWrappedPage = __PANEL_LITE__ ? null : lazy(() => import('@/features/wrapped/WrappedPage'));

export function AnnualReviewPage() {
  if (!LazyWrappedPage) return null;
  return (
    <Suspense fallback={<SplashScreen />}>
      <LazyWrappedPage />
    </Suspense>
  );
}
