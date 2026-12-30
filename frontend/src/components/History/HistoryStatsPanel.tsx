import { useEffect, useState } from 'react';
import { historyApi } from '../../services/historyApi';
import { Card } from '../ui/Card';
import { Spinner } from '../ui/Spinner';

const STAT_TYPES: { value: string; label: string }[] = [
  { value: 'user.registered', label: 'Регистрация' },
  { value: 'score.updated', label: 'Рекорды' },
  { value: 'shop.purchased', label: 'Покупки' },
  { value: 'payment.completed', label: 'Оплата' },
  { value: 'author.upserted', label: 'Авторы' },
];

export function HistoryStatsPanel() {
  const [grandTotal, setGrandTotal] = useState(0);
  const [byType, setByType] = useState<{ label: string; total: number }[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  useEffect(() => {
    let cancelled = false;
    void (async () => {
      try {
        setLoading(true);
        setError('');
        const all = await historyApi.list(1, 0, '');
        const rows = await Promise.all(
          STAT_TYPES.map(async (t) => {
            const r = await historyApi.list(1, 0, t.value);
            return { label: t.label, total: r.total ?? 0 };
          }),
        );
        if (cancelled) return;
        setGrandTotal(all.total ?? 0);
        setByType(rows.filter((r) => r.total > 0));
      } catch {
        if (!cancelled) setError('Не удалось загрузить сводку');
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  if (loading) {
    return (
      <div className="flex justify-center py-16">
        <Spinner size={40} />
      </div>
    );
  }

  if (error) {
    return (
      <div role="alert" className="rounded-sm border border-error/30 bg-error/10 px-4 py-3 text-sm text-error">
        {error}
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-4">
      <Card>
        <p className="text-xs font-medium uppercase tracking-wide text-text-muted">Всего событий</p>
        <p className="mt-1 font-hud text-3xl font-semibold text-horizon-gold">{grandTotal}</p>
        <p className="mt-2 text-sm text-text-secondary">За окно хранения (~30 дней), все типы</p>
      </Card>

      {byType.length === 0 ? (
        <p className="text-sm text-text-secondary">Пока нет событий по типам</p>
      ) : (
        <ul className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {byType.map((row) => (
            <Card key={row.label} as="li">
              <p className="text-sm text-text-secondary">{row.label}</p>
              <p className="mt-1 font-hud text-2xl font-semibold text-text-primary">{row.total}</p>
            </Card>
          ))}
        </ul>
      )}
    </div>
  );
}