// frontend/src/components/Leaderboard/Leaderboard.tsx
import { useEffect, useState, useRef } from 'react';
import api, { getLeaderboard } from '../../services/api';
import { Modal } from '../ui/Modal';
import { Button } from '../ui/Button';
import { FilterChip } from '../ui/FilterChip';
import { Icon, IconLabel } from '../ui/Icon';
import { GAME_LB_TABS, type GameTabId } from '../../lib/gameIcons';
import { formatScore } from '../../lib/formatPrice';

interface LeaderboardEntry {
  nickname: string;
  rank: number;
  userId: string;
  user_email: string;
  score: number;
}

type GameId = GameTabId;

const GAME_TABS = GAME_LB_TABS;

interface LeaderboardProps {
  /**
   * When set (in-game widget), show ONLY this game — no cross-game tabs.
   * Omit on global surfaces if a multi-game picker is desired.
   */
  gameId?: GameId;
}

export function Leaderboard({ gameId }: LeaderboardProps) {
  const locked = Boolean(gameId);
  const [entries, setEntries] = useState<LeaderboardEntry[]>([]);
  const [isOpen, setIsOpen] = useState(false);
  const [selectedGame, setSelectedGame] = useState<GameId>(gameId ?? 'hexagon');
  // const [selectedLevel, setSelectedLevel] = useState(1);
  const [selectedLevel] = useState(1);
  const wsRef = useRef<WebSocket | null>(null);

  useEffect(() => {
    if (gameId) setSelectedGame(gameId);
  }, [gameId]);

  const fetchLeaderboard = async (gid: GameId = selectedGame, level = selectedLevel) => {
    try {
      void level;
      const { data } = await getLeaderboard(gid, 10, 1);
      const raw = Array.isArray(data?.entries) ? data.entries : [];
      setEntries(
        raw.map((e: any, i: number) => ({
          rank: e.rank ?? i + 1,
          userId: e.userId || e.user_id || `anon-${i}`,
          user_email: e.user_email || '',
          nickname: e.nickname || '',
          score: typeof e.score === 'number' ? e.score : 0,
        })),
      );
    } catch (err) {
      console.error('Failed to fetch leaderboard:', err);
      setEntries([]);
    }
  };

  useEffect(() => {
    if (!isOpen) return;
    let cancelled = false;

    const connect = async () => {
      try {
        const { data } = await api.post<{ ticket?: string }>('/ws-ticket');
        if (cancelled || !data?.ticket) return;
        const proto = window.location.protocol === 'https:' ? 'wss' : 'ws';
        const ws = new WebSocket(
          `${proto}://${window.location.host}/ws/leaderboard?ticket=${encodeURIComponent(data.ticket)}`,
        );
        wsRef.current = ws;
        ws.onmessage = (event) => {
          try {
            const payload = JSON.parse(event.data);
            if (Array.isArray(payload)) {
              setEntries(payload.filter(Boolean));
            } else if (payload.entries && Array.isArray(payload.entries)) {
              setEntries(payload.entries.filter(Boolean));
            } else {
              void fetchLeaderboard(selectedGame);
            }
          } catch (e) {
            console.error('Failed to parse:', e);
          }
        };
        ws.onerror = (error) => {
          console.error('WebSocket error:', error);
        };
      } catch (err) {
        console.error('Failed to open leaderboard socket:', err);
      }
    };
    void connect();

    return () => {
      cancelled = true;
      if (wsRef.current && wsRef.current.readyState === WebSocket.OPEN) {
        wsRef.current.close();
      }
    };
  }, [selectedGame, isOpen]);

  useEffect(() => {
    if (isOpen) void fetchLeaderboard(selectedGame, selectedLevel);
  }, [selectedGame, selectedLevel, isOpen]);

  const handleOpen = () => {
    setIsOpen(true);
  };

  const titleGame = GAME_TABS.find((t) => t.id === selectedGame)?.label ?? 'Игра';

  return (
    <>
      <Button variant="secondary" size="sm" onClick={handleOpen}>
        <IconLabel name="trophy" iconClassName="h-3.5 w-3.5">
          Топ-10
        </IconLabel>
      </Button>

      <Modal
        open={isOpen}
        onClose={() => setIsOpen(false)}
        title={locked ? `Топ-10 — ${titleGame}` : 'Топ-10'}
      >
        {!locked && (
          <div className="mb-4 flex flex-wrap gap-2">
            {GAME_TABS.map((tab) => (
              <FilterChip
                key={tab.id}
                active={selectedGame === tab.id}
                onClick={() => setSelectedGame(tab.id)}
              >
                <IconLabel name={tab.icon}>{tab.label}</IconLabel>
              </FilterChip>
            ))}
          </div>
        )}

        {/* Flappy multi-level LB hidden — all games use level=1 board.
        {selectedGame === 'flappy' && (
          <label className="mb-3 flex items-center gap-2 text-sm text-text-primary">
            Уровень
            <select
              className="rounded-sm border border-white/15 bg-void px-2 py-1"
              value={selectedLevel}
              onChange={(e) =>
                setSelectedLevel(Math.min(10, Math.max(1, parseInt(e.target.value, 10) || 1)))
              }
            >
              {Array.from({ length: 10 }, (_, i) => i + 1).map((lv) => (
                <option key={lv} value={lv}>
                  {lv}
                </option>
              ))}
            </select>
          </label>
        )}
        */}

        {entries.length === 0 ? (
          <p className="py-8 text-center text-text-secondary">Нет данных</p>
        ) : (
          <div className="flex flex-col gap-2">
            {entries.map((entry, idx) => {
              if (!entry) return null;
              const rank = entry.rank ?? idx + 1;
              const score =
                typeof entry.score === 'number' && Number.isFinite(entry.score)
                  ? entry.score
                  : 0;

              return (
                <div
                  key={entry.userId || idx}
                  className="flex items-center gap-3 rounded-sm border border-white/10 bg-nebula-elevated/40 px-3 py-2"
                >
                  <div className="flex w-8 items-center justify-center gap-0.5 font-hud text-sm text-text-secondary">
                    {rank <= 3 ? <Icon name="medal" className="h-3.5 w-3.5 text-horizon-gold" /> : null}
                    {rank}
                  </div>
                  <div className="flex flex-1 items-center gap-2 overflow-hidden">
                    <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full bg-gradient-to-br from-horizon-gold to-horizon-ember text-xs font-semibold text-void">
                      {entry.user_email?.split('@')[0]?.charAt(0).toUpperCase() || '?'}
                    </div>
                    <span className="truncate text-sm text-text-primary">
                      {/* {entry.user_email?.split('@')[0] || 'Аноним'} */}
                      {entry.nickname || entry.user_email?.split('@')[0] || 'Аноним'}
                    </span>
                  </div>
                  <div className="font-hud text-sm tabular-nums text-horizon-gold">
                    {formatScore(score)}
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </Modal>
    </>
  );
}
