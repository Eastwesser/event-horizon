/** Up-swipe on mobile to trigger score submit (2048 / Pancaker game-over). */

export const SWIPE_SUBMIT_MIN_PX = 56;

export function isSwipeUp(dx: number, dy: number, minPx = SWIPE_SUBMIT_MIN_PX): boolean {
  return dy < -minPx && Math.abs(dy) > Math.abs(dx);
}

export function isSwipeUpFromPoints(
  startX: number,
  startY: number,
  endX: number,
  endY: number,
  minPx = SWIPE_SUBMIT_MIN_PX,
): boolean {
  return isSwipeUp(endX - startX, endY - startY, minPx);
}