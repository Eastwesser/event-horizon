import { boostUnrankedToast } from '../components/Games/BoostCheckbox';

type SubmitPayload = {
  ranked?: boolean;
  rank?: number;
  message?: string;
};

/** User-facing toast after POST /game/submit when the run counted for the leaderboard. */
export function rankedSubmitSuccessMessage(data: SubmitPayload): string {
  const rank = Number(data.rank);
  if (rank > 0) {
    return `Счёт сохранён · место в таблице: ${rank}`;
  }
  return 'Счёт сохранён · рекорд в лидерборд';
}

export function submitOutcomeMessage(
  data: SubmitPayload,
  runBoosted: boolean,
): string {
  const ranked =
    data.ranked === true &&
    !runBoosted &&
    !String(data.message || '').includes('not ranked');
  if (!ranked) {
    return boostUnrankedToast();
  }
  return rankedSubmitSuccessMessage(data);
}