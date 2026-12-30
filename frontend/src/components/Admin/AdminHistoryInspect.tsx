import { useEffect, useState } from 'react';
import { historyApi, type HistoryEvent } from '../../services/historyApi';
import { Card } from '../ui/Card';
import { Button } from '../ui/Button';
import { Spinner } from '../ui/Spinner';

type Props = {
  initialUserId?: string;
};

export function AdminHistoryInspect({ initialUserId = '' }: Props) {
  const [userId, setUserId] = useState(initialUserId);
  const [draft, setDraft] = useState(initialUserId);
  const [events, setEvents] = useState<HistoryEvent[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');

  const loadById = async (id: string) => {
    setLoading(true);
    setError('');
    try {
      const data = await historyApi.adminList(id, 10, 0);
      setUserId(id);
      setEvents(data.events ?? []);
      setTotal(data.total ?? 0);
    } catch {
      setError('Не удалось загрузить историю (нужна роль admin)');
    } finally {
      setLoading(false);
    }
  };

  const load = async () => {
    const id = draft.trim();
    if (!id) {
      setError('Укажите user_id');
      return;
    }
    await loadById(id);
  };

  useEffect(() => {
    const id = initialUserId.trim();
    if (!id) return;
    setDraft(id);
    void loadById(id);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [initialUserId]);

  return (
    <div className="flex flex-col gap-4">
      <p className="text-sm text-text-secondary">
        Служебный просмотр событий пользователя (JSON). Окно хранения ~30 дней; лимит страницы — 10 записей.
      </p>
      <form
        className="flex flex-wrap gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          void load();
        }}
      >
        <input
          type="text"
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          placeholder="user_id (UUID)"
          className="min-w-[16rem] flex-1 rounded-sm border border-white/10 bg-nebula px-3 py-2 font-mono text-sm text-text-primary focus:border-photon-cyan/50"
        />
        <Button type="submit" size="sm" variant="secondary" disabled={loading}>
          Загрузить
        </Button>
      </form>

      {error && (
        <Card className="border-error/30 bg-error/10 text-sm text-error">{error}</Card>
      )}

      {loading ? (
        <div className="flex justify-center py-12">
          <Spinner />
        </div>
      ) : userId && events.length === 0 && !error ? (
        <p className="text-sm text-text-secondary">Нет событий для user_id={userId}</p>
      ) : null}

      {userId && events.length > 0 && (
        <>
          <p className="text-sm text-text-secondary">
            user_id: <span className="font-mono text-text-primary">{userId}</span> · показано{' '}
            {events.length} из {total}
          </p>
          <pre className="max-h-[32rem] overflow-auto rounded-md border border-white/10 bg-void p-4 font-mono text-xs text-text-primary">
            {JSON.stringify({ user_id: userId, total, events }, null, 2)}
          </pre>
        </>
      )}
    </div>
  );
}