import { useEffect, useRef } from 'react';
import { isSwipeUpFromPoints } from '../lib/swipeSubmit';

/**
 * Listens for upward swipe while `enabled` (e.g. game-over modal open).
 * Uses window so it works over modals.
 */
export function useSwipeSubmitGesture(onSubmit: () => void, enabled: boolean) {
  const start = useRef<{ x: number; y: number } | null>(null);
  const onSubmitRef = useRef(onSubmit);
  onSubmitRef.current = onSubmit;

  useEffect(() => {
    if (!enabled) return;

    const onTouchStart = (e: TouchEvent) => {
      const t = e.touches[0];
      if (!t) return;
      start.current = { x: t.clientX, y: t.clientY };
    };

    const onTouchEnd = (e: TouchEvent) => {
      const s = start.current;
      start.current = null;
      const t = e.changedTouches[0];
      if (!s || !t) return;
      if (isSwipeUpFromPoints(s.x, s.y, t.clientX, t.clientY)) {
        onSubmitRef.current();
      }
    };

    window.addEventListener('touchstart', onTouchStart, { passive: true });
    window.addEventListener('touchend', onTouchEnd, { passive: true });
    return () => {
      window.removeEventListener('touchstart', onTouchStart);
      window.removeEventListener('touchend', onTouchEnd);
    };
  }, [enabled]);
}