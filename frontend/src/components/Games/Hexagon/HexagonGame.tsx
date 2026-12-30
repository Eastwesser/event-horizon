// frontend/src/components/Games/Hexagon/HexagonGame.tsx
import { useEffect, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { DndProvider } from 'react-dnd';
import { HTML5Backend } from 'react-dnd-html5-backend';
import { HexGrid } from './HexGrid';
import { Tray } from './Tray';
import { Balance } from '../../Billing/Balance';
import { useGameStore } from './gameStore';
import { useSkins } from '../../../hooks/useSkins';
import { useGameBoost } from '../../../hooks/useGameBoost';
import { GameShell, ScoreChip } from '../../ui/GameShell';
import { Button } from '../../ui/Button';
import { Modal } from '../../ui/Modal';
import { Spinner } from '../../ui/Spinner';
import Notification from '../../Common/Notification/Notification';
import { BoostCheckbox, boostUnrankedToast } from '../BoostCheckbox';
import { rankedSubmitSuccessMessage } from '../../../lib/gameSubmitToast';
import { GameOverActions } from '../GameOverActions';
import { GameHelp } from '../../../lib/GameHelp';
import { pluralBliny } from '../../../lib/pluralize';
import { Icon } from '../../ui/Icon';
import { cn } from '../../../lib/cn';
import { useSwipeSubmitGesture } from '../../../hooks/useSwipeSubmitGesture';
import { SwipeSubmitHint } from '../SwipeSubmitHint';

export function HexagonGame() {
  const navigate = useNavigate();
  const token = localStorage.getItem('accessToken');
  const { skins, loading: skinsLoading } = useSkins();
  const [useSpacePancakes, setUseSpacePancakes] = useState(false);
  const [runReady, setRunReady] = useState(false);
  const [picked, setPicked] = useState<{ id: number; type: string; count: number } | null>(null);
  const [saveMessage, setSaveMessage] = useState<{ type: 'success' | 'error'; text: string } | null>(
    null,
  );
  const {
    useBoost,
    setUseBoost,
    boostBusy,
    armBoost,
    boostError,
    setBoostError,
  } = useGameBoost('hexagon');

  const {
    score,
    level,
    tiles,
    tray,
    targetScore,
    initGame,
    addPancakeToHex,
    isGameOver,
    finalScore,
    setGameOver,
    submitScore,
    boosted,
    boostHighlight,
    lastSubmitRanked,
    lastSubmitPayload,
  } = useGameStore();

  useEffect(() => {
    const saved = localStorage.getItem('hexagon_space_pancakes');
    if (saved !== null) setUseSpacePancakes(saved === 'true');
  }, []);

  const toggleSpacePancakes = () => {
    const newVal = !useSpacePancakes;
    setUseSpacePancakes(newVal);
    localStorage.setItem('hexagon_space_pancakes', String(newVal));
  };

  useEffect(() => {
    if (!token) navigate('/login');
  }, [token, navigate]);

  useEffect(() => {
    if (boostError) {
      setSaveMessage({ type: 'error', text: boostError });
      setBoostError(null);
    }
  }, [boostError, setBoostError]);

  const beginRun = async () => {
    if (boostBusy) return;
    try {
      const { boostId, boosted: isBoosted } = await armBoost();
      initGame({ boosted: isBoosted, boostId });
      setPicked(null);
      setRunReady(true);
    } catch {
      /* handled */
    }
  };

  const handleDrop = (item: { id: number }, coord: { q: number; r: number }) => {
    addPancakeToHex(item.id, coord);
    setPicked(null);
  };

  const handleEndGame = () => {
    setGameOver(score);
  };

  const handleBack = () => navigate('/#games');

  useSwipeSubmitGesture(
    () => void submitScore(),
    isGameOver && lastSubmitRanked !== true,
  );

  const spaceActive = useSpacePancakes && skins.hexagon.hasSpacePancakes;

  if (skinsLoading) {
    return (
      <div className="flex min-h-screen items-center justify-center bg-void">
        <Spinner size={56} />
      </div>
    );
  }

  return (
    <DndProvider backend={HTML5Backend}>
      <GameShell
        title="Pancaker"
        onBack={handleBack}
        gameId="hexagon"
        actions={<Balance />}
        width="wide"
        stats={
          <>
            <ScoreChip
              label="Счёт"
              value={score}
              className="[&_span:last-child]:text-horizon-gold"
            />
            <ScoreChip
              label="Уровень"
              value={level}
              className="[&_span:last-child]:text-photon-cyan"
            />
            <ScoreChip label="Цель" value={`${score}/${targetScore}`} />
          </>
        }
        controls={
          <>
            <Button variant="primary" size="sm" onClick={() => void beginRun()} disabled={boostBusy}>
              {boostBusy ? 'Старт…' : runReady ? 'Новая игра' : 'Старт'}
            </Button>
            <Button variant="danger" size="sm" onClick={handleEndGame} disabled={!runReady}>
              Завершить
            </Button>
            {skins.hexagon.hasSpacePancakes && (
              <button
                type="button"
                onClick={toggleSpacePancakes}
                title="Космические блины"
                className={cn(
                  'rounded-sm border px-3 py-1.5 text-sm transition-colors',
                  spaceActive
                    ? 'border-photon-cyan/50 bg-photon-cyan/15 text-photon-cyan'
                    : 'border-white/10 text-text-secondary hover:border-white/20 hover:text-text-primary',
                )}
              >
                Космические блины
              </button>
            )}
            <BoostCheckbox useBoost={useBoost} onChange={setUseBoost} disabled={boostBusy} gameId={'hexagon'} />
          </>
        }
        help={<GameHelp gameId="hexagon" />}
      >
        {saveMessage && (
          <Notification
            type={saveMessage.type}
            message={saveMessage.text}
            onClose={() => setSaveMessage(null)}
          />
        )}
        {runReady ? (
          <div className="hex-stage flex min-h-0 w-full flex-1 flex-col items-center justify-center gap-1 overflow-hidden">
            <HexGrid
              tiles={tiles}
              onDrop={handleDrop}
              skinMode={spaceActive ? 'space' : 'default'}
              boostHighlight={boostHighlight}
              picked={picked}
            />
            <Tray
              stacks={tray}
              skinMode={spaceActive ? 'space' : 'default'}
              pickedId={picked?.id ?? null}
              onPick={(stack) =>
                setPicked((cur) => (cur?.id === stack.id ? null : { id: stack.id, type: stack.type, count: stack.count }))
              }
            />
          </div>
        ) : (
          <p className="p-6 text-text-secondary">Нажмите Старт — boost по желанию (ниже / в «Как играть»)</p>
        )}
      </GameShell>

      <Modal open={isGameOver} onClose={() => {}} title="Игра окончена">
        <SwipeSubmitHint />
        <p className="text-text-secondary">Вы испекли {pluralBliny(finalScore)}!</p>
        {boosted && <p className="mt-3 text-sm text-horizon-gold">{boostUnrankedToast()}</p>}
        {!boosted && lastSubmitRanked === true && (
          <p className="mt-3 inline-flex items-center gap-2 text-sm text-success">
            <Icon name="check" className="h-4 w-4" aria-hidden />
            {rankedSubmitSuccessMessage((lastSubmitPayload ?? {}) as { rank?: number })}
          </p>
        )}
        <div className="mt-5 text-center">
          <p className="text-xs font-medium uppercase tracking-wide text-text-muted">Очки</p>
          <p className="font-hud text-3xl font-bold text-horizon-gold">{finalScore}</p>
        </div>
        <GameOverActions
          onNewGame={() => void beginRun()}
          onHome={handleBack}
          onSave={() => void submitScore()}
          saveLabel={lastSubmitRanked === true ? 'Сохранено' : 'Сохранить рекорд'}
          busy={boostBusy}
        />
      </Modal>
    </DndProvider>
  );
}
