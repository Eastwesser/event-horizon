import { Link } from 'react-router-dom';
import { PageHeader } from '../ui/PageHeader';
import { PageShell } from '../ui/PageShell';

type Kind = 'terms' | 'privacy' | 'cookies';

const copy: Record<Kind, { title: string; body: string[] }> = {
  terms: {
    title: 'Пользовательское соглашение',
    body: [
      'Event Horizon — платформа мини-игр и витрина авторских карточек. Регистрируясь, вы соглашаетесь играть честно и не пытаться ломать сервис.',
      'Билетики и лампы — внутриигровая валюта. Они не являются деньгами и не обмениваются на рубли автоматически.',
      'Авторы публикуют товары сами. Администрация может скрыть карточку с указанием причины.',
    ],
  },
  privacy: {
    title: 'Политика конфиденциальности',
    body: [
      'Мы храним email, никнейм, игровые результаты и историю покупок, чтобы сервис работал.',
      'Пароли хранятся только как bcrypt-хеш. Сессии живут в Redis и отзываются при выходе или смене пароля.',
      'Мы не продаём персональные данные. Вопросы: форма обратной связи на сайте.',
    ],
  },
  cookies: {
    title: 'Cookie и локальное хранилище',
    body: [
      'Сайт сохраняет токены входа и настройки интерфейса в localStorage браузера.',
      'Это нужно, чтобы не вводить пароль на каждой странице. Вы можете очистить данные сайта в браузере.',
    ],
  },
};

export function LegalPage({ kind }: { kind: Kind }) {
  const page = copy[kind];
  return (
    <PageShell>
      <PageHeader title={page.title} />
      <div className="space-y-4 text-text-secondary">
        {page.body.map((p) => (
          <p key={p}>{p}</p>
        ))}
      </div>
      <p className="mt-8 text-sm">
        <Link to="/" className="text-horizon-cyan hover:underline">
          На главную
        </Link>
      </p>
    </PageShell>
  );
}

export function CookieBanner() {
  const key = 'eh_cookie_ok';
  if (typeof localStorage !== 'undefined' && localStorage.getItem(key) === '1') {
    return null;
  }
  return (
    <div className="fixed bottom-0 left-0 right-0 z-50 border-t border-white/10 bg-nebula/95 px-4 py-3 text-sm text-text-secondary">
      <div className="mx-auto flex max-w-6xl flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
        <p>
          Мы используем localStorage для входа.{' '}
          <Link to="/cookies" className="text-horizon-cyan hover:underline">
            Подробнее
          </Link>
        </p>
        <button
          type="button"
          className="rounded-md border border-white/15 px-3 py-1 text-text-primary hover:bg-white/5"
          onClick={() => {
            localStorage.setItem(key, '1');
            window.location.reload();
          }}
        >
          Понятно
        </button>
      </div>
    </div>
  );
}
