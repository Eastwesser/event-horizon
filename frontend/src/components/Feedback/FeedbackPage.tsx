import { useState, type FormEvent } from 'react';
import { useNavigate } from 'react-router-dom';
import { submitFeedback } from '../../services/api';
import { PageHeader } from '../ui/PageHeader';
import { PageShell } from '../ui/PageShell';
import { Button } from '../ui/Button';

const CATEGORIES = [
  { id: 'bug', label: 'Ошибка' },
  { id: 'idea', label: 'Идея' },
  { id: 'ux', label: 'Удобство' },
  { id: 'other', label: 'Другое' },
] as const;

export function FeedbackPage() {
  const navigate = useNavigate();
  const [category, setCategory] = useState<string>('idea');
  const [message, setMessage] = useState('');
  const [contactEmail, setContactEmail] = useState('');
  const [rating, setRating] = useState(0);
  const [sending, setSending] = useState(false);
  const [done, setDone] = useState(false);
  const [error, setError] = useState('');

  const onSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const text = message.trim();
    if (!text) {
      setError('Напишите сообщение');
      return;
    }
    setSending(true);
    setError('');
    try {
      await submitFeedback({
        message: text,
        category,
        contact_email: contactEmail.trim() || undefined,
        rating: rating >= 1 && rating <= 5 ? rating : undefined,
      });
      setDone(true);
    } catch {
      setError('Не удалось отправить. Попробуйте позже.');
    } finally {
      setSending(false);
    }
  };

  return (
    <PageShell width="narrow">
      <PageHeader title="Обратная связь" onBack={() => navigate(-1)} backLabel="Назад" />

      {done ? (
        <div className="space-y-4 text-text-secondary">
          <p className="text-lg text-text-primary">Спасибо! Мы сохранили ваше сообщение.</p>
          <Button onClick={() => navigate('/')}>На главную</Button>
        </div>
      ) : (
        <form className="space-y-5" onSubmit={onSubmit}>
          <div>
            <label className="mb-2 block text-sm text-text-muted" htmlFor="feedback-category">
              Тема
            </label>
            <select
              id="feedback-category"
              className="w-full rounded-md border border-white/10 bg-nebula px-3 py-2 text-text-primary"
              value={category}
              onChange={(e) => setCategory(e.target.value)}
            >
              {CATEGORIES.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.label}
                </option>
              ))}
            </select>
          </div>

          <div>
            <p className="mb-2 text-sm text-text-muted">Насколько вам нравится Event Horizon?</p>
            <div className="mb-4 flex gap-2">
              {[1, 2, 3, 4, 5].map((n) => (
                <button
                  key={n}
                  type="button"
                  className={`rounded-md border px-3 py-1 text-sm ${
                    rating === n
                      ? 'border-horizon-gold bg-horizon-gold/20 text-horizon-gold'
                      : 'border-white/10 text-text-secondary hover:border-white/20'
                  }`}
                  onClick={() => setRating(n)}
                  aria-label={`Оценка ${n}`}
                >
                  {n}
                </button>
              ))}
            </div>
          </div>

          <div>
            <label className="mb-2 block text-sm text-text-muted" htmlFor="feedback-message">
              Сообщение
            </label>
            <textarea
              id="feedback-message"
              className="min-h-[140px] w-full rounded-md border border-white/10 bg-nebula px-3 py-2 text-text-primary"
              maxLength={2000}
              value={message}
              onChange={(e) => setMessage(e.target.value)}
              placeholder="Что улучшить, что сломалось, что понравилось?"
            />
          </div>

          <div>
            <label className="mb-2 block text-sm text-text-muted" htmlFor="feedback-email">
              Email для ответа (необязательно)
            </label>
            <input
              id="feedback-email"
              type="email"
              className="w-full rounded-md border border-white/10 bg-nebula px-3 py-2 text-text-primary"
              value={contactEmail}
              onChange={(e) => setContactEmail(e.target.value)}
              autoComplete="email"
            />
          </div>

          {error && <p className="text-sm text-horizon-ember">{error}</p>}

          <Button type="submit" disabled={sending}>
            {sending ? 'Отправляем…' : 'Отправить'}
          </Button>
        </form>
      )}
    </PageShell>
  );
}