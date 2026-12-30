import { useEffect, useState, type ReactNode } from 'react';
import { adminApi, type InventoryStats, type TopExpensiveItem } from '../../services/adminApi';
import { formatTicketPrice } from '../../lib/formatPrice';
import { Badge } from '../ui/Badge';
import { Button } from '../ui/Button';
import { Card } from '../ui/Card';
import { Spinner } from '../ui/Spinner';
import { StatCard } from '../ui/StatCard';
import { Icon } from '../ui/Icon';
import { Modal } from '../ui/Modal';
import { inventoryApi, type InventoryItem } from '../../services/inventoryApi';
import { groupAuthorsByEmail, type AuthorGroup } from './adminInventoryStatsMerge';

function truncateId(id: string): string {
  if (id.length <= 12) return id;
  return `${id.slice(0, 4)}…${id.slice(-4)}`;
}

function sortedEntries(map: Record<string, number>): [string, number][] {
  return Object.entries(map).toSorted((a, b) => {
    if (b[1] !== a[1]) return b[1] - a[1];
    return a[0].localeCompare(b[0]);
  });
}

function CountList({
  title,
  entries,
  renderKey,
}: {
  title: string;
  entries: [string, number][];
  renderKey: (key: string) => ReactNode;
}) {
  return (
    <Card className="flex flex-col gap-3 p-4">
      <h3 className="text-sm font-medium text-text-primary">{title}</h3>
      {entries.length === 0 ? (
        <p className="py-6 text-center text-sm text-text-muted">Нет данных</p>
      ) : (
        <ul className="flex flex-col gap-2">
          {entries.map(([key, count]) => (
            <li
              key={key}
              className="flex items-center justify-between gap-3 border-b border-white/5 pb-2 last:border-0 last:pb-0"
            >
              <span className="min-w-0 truncate text-sm text-text-secondary">{renderKey(key)}</span>
              <Badge tone="indigo">{count}</Badge>
            </li>
          ))}
        </ul>
      )}
    </Card>
  );
}

function TopExpensiveList({ items }: { items: TopExpensiveItem[] }) {
  return (
    <Card className="flex flex-col gap-3 p-4">
      <h3 className="text-sm font-medium text-text-primary">Топ-5 по цене</h3>
      {items.length === 0 ? (
        <p className="py-6 text-center text-sm text-text-muted">Нет данных</p>
      ) : (
        <ol className="flex flex-col gap-2">
          {items.map((item, i) => (
            <li
              key={item.id || `${item.name}-${i}`}
              className="flex items-center justify-between gap-3 border-b border-white/5 pb-2 last:border-0 last:pb-0"
            >
              <span className="min-w-0 truncate text-sm text-text-secondary">
                <span className="mr-2 font-hud text-text-muted">{i + 1}.</span>
                {item.name || '—'}
              </span>
              <Badge tone="gold">
                <span className="inline-flex items-center gap-1">
                  <Icon name="ticket" className="h-3 w-3" />
                  {formatTicketPrice(item.price)}
                </span>
              </Badge>
            </li>
          ))}
        </ol>
      )}
    </Card>
  );
}

export function AdminInventoryStats() {
  const [stats, setStats] = useState<InventoryStats | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [reloadKey, setReloadKey] = useState(0);
  const [selectedType, setSelectedType] = useState<string | null>(null);
  const [typeItems, setTypeItems] = useState<InventoryItem[]>([]);
  const [selectedAuthor, setSelectedAuthor] = useState<AuthorGroup | null>(null);
  const [authorItems, setAuthorItems] = useState<InventoryItem[]>([]);
  const [loadingItems, setLoadingItems] = useState(false);

  const openTypeModal = async (type: string) => {
    setSelectedType(type === 'Тип не указан' ? '' : type);
    setLoadingItems(true);
    try {
      // Запрашиваем все товары, фильтруя по типу (если пустой — без фильтра)
      const res = await inventoryApi.searchAllItems(
        type === 'Тип не указан' ? {} : { type }
      );
      // Если ищем "Тип не указан", фильтруем вручную
      const items = type === 'Тип не указан' 
        ? res.items.filter((i) => !i.type) 
        : res.items;
      setTypeItems(items);
    } catch (e) {
      console.error(e);
    } finally {
      setLoadingItems(false);
    }
  };

  const openAuthorModal = async (group: AuthorGroup) => {
    setSelectedAuthor(group);
    setLoadingItems(true);
    try {
      const pages = await Promise.all(
        group.authorIds.map((authorId) => inventoryApi.searchAllItems({ author_id: authorId })),
      );
      const seen = new Set<string>();
      const items: InventoryItem[] = [];
      for (const page of pages) {
        for (const item of page.items ?? []) {
          if (!item?.id || seen.has(item.id)) continue;
          seen.add(item.id);
          items.push(item);
        }
      }
      items.sort((a, b) => (a.name || '').localeCompare(b.name || ''));
      setAuthorItems(items);
    } catch (e) {
      console.error(e);
      setAuthorItems([]);
    } finally {
      setLoadingItems(false);
    }
  };

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError('');
    void adminApi
      .getInventoryStats()
      .then((res) => {
        if (!cancelled) setStats(res);
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        const status = (err as { response?: { status?: number } })?.response?.status;
        setError(status === 403 ? 'Доступ запрещён' : 'Не удалось загрузить статистику');
        setStats(null);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [reloadKey]);

  // const byType = stats ? sortedEntries(stats.by_type) : [];
  const byType = stats ? sortedEntries(
    Object.fromEntries(
      Object.entries(stats.by_type).map(([type, count]) => [
        type === '' ? 'Тип не указан' : type, // если пусто — показываем 'Без типа'
        count,
      ])
    )
  ) : [];
  const authorGroups = stats
    ? groupAuthorsByEmail(stats.by_author, stats.author_emails ?? {})
    : [];
  const byAuthor: [string, number][] = authorGroups.map((g) => [g.label, g.count]);
  const distinctAuthors = authorGroups.length;
  const isEmpty =
    !!stats &&
    stats.total_items === 0 &&
    byType.length === 0 &&
    byAuthor.length === 0;

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-lg font-medium text-text-primary">Статистика инвентаря</h2>
        <Button
          type="button"
          size="sm"
          variant="ghost"
          disabled={loading}
          onClick={() => setReloadKey((k) => k + 1)}
        >
          Обновить
        </Button>
      </div>

      {error && (
        <Card className="flex flex-wrap items-center justify-between gap-3 border-error/30 bg-error/10 text-sm text-error">
          <span>{error}</span>
          <Button type="button" size="sm" variant="ghost" onClick={() => setReloadKey((k) => k + 1)}>
            Повторить
          </Button>
        </Card>
      )}

      {loading ? (
        <div className="flex justify-center py-16">
          <Spinner />
        </div>
      ) : isEmpty ? (
        <p className="py-12 text-center text-text-secondary">В инвентаре пока нет товаров</p>
      ) : stats ? (
        <>
          <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
            <StatCard value={stats.total_items} label="Всего товаров" tone="indigo" />
            <StatCard value={stats.total_stock} label="Всего stock" tone="gold" />
            <StatCard
              value={Object.keys(stats.by_type).length}
              label="Типов товаров"
              tone="indigo"
            />
            <StatCard
              value={distinctAuthors}
              label="Авторов"
              tone="cyan"
              sub={
                stats.distinct_author_ids != null && stats.distinct_author_ids !== distinctAuthors
                  ? `${stats.distinct_author_ids} UUID → ${distinctAuthors} по email`
                  : undefined
              }
            />
          </div>

          <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
            <CountList 
              title="По типу" 
              entries={byType} 
              renderKey={(key) => (
                <button
                  type="button"
                  onClick={() => void openTypeModal(key)}
                  className="hover:text-horizon-cyan hover:underline text-left"
                >
                  {key}
                </button>
              )} 
            />
            
            <CountList
              title="По автору"
              entries={byAuthor}
              renderKey={(key) => {
                const group = authorGroups.find((g) => g.label === key);
                const title =
                  group && group.authorIds.length > 1
                    ? group.authorIds.join(', ')
                    : group?.authorIds[0] ?? key;
                const showHud = !key.includes('@');
                return (
                  <button
                    type="button"
                    title={title}
                    onClick={() => {
                      if (group) void openAuthorModal(group);
                    }}
                    className="hover:text-horizon-cyan hover:underline text-left min-w-0 truncate"
                  >
                    {showHud ? <span className="font-hud">{truncateId(key)}</span> : key}
                  </button>
                );
              }}
            />
            <TopExpensiveList items={stats.top_expensive} />
          </div>
        </>
      ) : null}

      {selectedType !== null && (
        <Modal
          open
          onClose={() => setSelectedType(null)}
          title={`Товары: ${selectedType || 'Без типа'}`}
          className="max-w-2xl"
        >
          {loadingItems ? (
            <Spinner />
          ) : typeItems.length === 0 ? (
            <p className="text-text-secondary">Товары не найдены</p>
          ) : (
            <ul className="flex flex-col gap-2">
              {typeItems.map((item) => (
                <li key={item.id} className="border-b border-white/10 pb-2 flex justify-between">
                  <span>{item.name}</span>
                  <span className="text-text-muted">{item.author_id.slice(0, 8)}…</span>
                </li>
              ))}
            </ul>
          )}
        </Modal>
      )}

      {selectedAuthor !== null && (
        <Modal
          open
          onClose={() => setSelectedAuthor(null)}
          title={`Товары автора: ${selectedAuthor.label}`}
          className="max-w-2xl"
        >
          {loadingItems ? (
            <Spinner />
          ) : authorItems.length === 0 ? (
            <p className="text-text-secondary">Товары не найдены</p>
          ) : (
            <ul className="flex flex-col gap-2">
              {authorItems.map((item) => (
                <li key={item.id} className="border-b border-white/10 pb-2 flex justify-between gap-3">
                  <span className="min-w-0 truncate">{item.name}</span>
                  <Badge tone="indigo">{item.type || '—'}</Badge>
                </li>
              ))}
            </ul>
          )}
        </Modal>
      )}
    </div>
  );
}
