# Frontend

Два независимых Next.js-приложения:

- `user/` — личный кабинет пользователя.
- `admin/` — панель администратора.

## Стек

- Next.js 16 (App Router)
- TypeScript
- Tailwind CSS v4
- shadcn/ui (base-ui)
- TanStack Query
- Zustand
- react-hook-form + zod
- i18next (RU/EN)

## Запуск

```bash
cd frontend/user
npm install
cp .env.example .env.local
npm run dev
```

```bash
cd frontend/admin
npm install
cp .env.example .env.local
npm run dev
```

## Переменные окружения

```env
# Браузер использует same-origin URL; внутренний Docker hostname здесь не указывается.
NEXT_PUBLIC_API_URL=
# Next.js rewrite на backend при локальной разработке.
API_INTERNAL_URL=http://localhost:8080
NEXT_PUBLIC_GOOGLE_CLIENT_ID=
NEXT_PUBLIC_TELEGRAM_BOT_USERNAME=
```

Next.js проксирует `/api/*` на `API_INTERNAL_URL`. В Docker это `http://panel-api:8080`, а браузер обращается к тому же публичному домену frontend. User UI дополнительно проксирует `/sub/*`.
