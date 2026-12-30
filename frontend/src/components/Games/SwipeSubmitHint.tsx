/** Shown on small screens when game-over allows swipe-up submit. */
export function SwipeSubmitHint() {
  return (
    <p className="mb-3 text-center text-xs text-text-muted min-[640px]:hidden">
      Свайп вверх — сохранить рекорд
    </p>
  );
}