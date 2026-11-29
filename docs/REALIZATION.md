# VPN-сервис: план реализации

**Дата:** 2026-09-05
**Архитектура:** управляющий VPS (panel + DB) + VPN-ноды (XRay)
**Бэкенд:** Go 1.25
**Фронтенд:** Next.js (TypeScript)
**База данных:** PostgreSQL 16 + Redis
**Ingress:** Nginx Proxy Manager (контейнер)
**Деплой:** Docker Compose → Kubernetes (minikube)
**Принцип:** всё работает в контейнерах, никакой установки ПО на хост VPS.

> **Статус Step 2:** локальные критерии завершены. Loopback PostgreSQL integration, `go test -race ./...` и `go vet ./...` прошли; in-place upgrade `vpn-step0`, раздельная auth, refresh/logout, Playwright admin login и restore обеих БД проверены. Существующие volumes и UUID сохранены, стек остаётся запущенным. Это локальный результат, а не production rollout: реальные VPS не изменялись.

---

## Архитектура

```text
┌──────────────────────── VPS 1 (Control Plane) ────────────────────────┐
│  Домен: panel.example.com                                              │
│                                                                        │
│  ┌─────────────┐  ┌─────────────┐  ┌─────────────┐  ┌─────────────┐   │
│  │ Admin UI    │  │ User UI     │  │  Panel API  │  │ PostgreSQL  │   │
│  │  Next.js    │  │  Next.js    │  │   Go        │  │   + Redis   │   │
│  └──────┬──────┘  └──────┬──────┘  └──────┬──────┘  └─────────────┘   │
│         │                │                │                           │
│         └────────────────┴────────────────┘                           │
│                          │                                             │
│           Nginx Proxy Manager (контейнер)                              │
│                          │                                             │
│         ◄────────────────┘──── исходящие HTTPS-соединения от нод       │
└──────────────┬─────────────────────────────────────────────────────────┘
               │
               ▼
┌──────────────────────── VPS 2+ (VPN Nodes) ───────────────────────────┐
│                                                                        │
│  ┌───────────┐    ┌─────────────┐    ┌─────────────┐                  │
│  │node-agent │───▶│ XRay-core   │    │ decoy-site  │                  │
│  │ container │    │ VLESS+REALITY│   │             │                  │
│  └───────────┘    └──────┬──────┘    └─────────────┘                  │
│                          │                                            │
│                       :443/tcp                                         │
│                  Публичный IP ноды                                     │
└────────────────────────────────────────────────────────────────────────┘
```

**Ключевое решение:** на каждой VPN-ноде работает `node-agent` в контейнере. Агент сам подключается к панели по WSS, получает конфигурацию и управляет XRay. Не требуется ручная настройка WireGuard или открытие управляющих портов на ноде.

---

## Подтверждённый стек

```text
Control Plane (VPS 1) — всё в Docker:
  - Go 1.25 (Panel API)
  - Next.js (Admin UI + User UI)
  - PostgreSQL 16
  - Redis
  - Nginx Proxy Manager (ingress + Let's Encrypt)

VPN Node (VPS 2+) — всё в Docker:
  - node-agent (Go, контейнер)
  - XRay-core (VLESS + REALITY)
  - decoy-site (nginx, контейнер)

Auth:
  - Email + password (Argon2id + JWT)
  - Google OAuth 2.0
  - Telegram Login Widget

Deployment:
  - Docker Compose (сейчас)
  - Kubernetes / minikube (манифесты готовы)
```

---

## Фактическая структура репозитория

```text
vpn/
├── backend/                    # Go API + node-agent
│   ├── cmd/
│   │   ├── panel/              # Panel API main
│   │   └── agent/              # node-agent main
│   ├── internal/
│   │   ├── config/             # Config под режимы panel и agent
│   │   ├── server/             # HTTP-сервер и роутинг
│   │   ├── auth/               # раздельные admin/customer JWT, OAuth, Telegram, sessions
│   │   ├── admins/             # admin identity repository для vpn_admin
│   │   ├── users/              # customer users в vpn_service
│   │   ├── nodes/              # управление VPN-нодами, enroll-токены
│   │   ├── devices/            # устройства пользователей (VLESS UUID)
│   │   ├── offerings/          # страны/тарифы
│   │   ├── billing/            # подписки
│   │   ├── payments/           # Provider-интерфейс, stub, skeleton platega.io
│   │   ├── clientapps/         # ссылки на клиентские приложения
│   │   ├── subscription/       # VLESS URI, sing-box JSON, QR, /sub/{token}
│   │   ├── traffic/            # метрики трафика с нод
│   │   ├── xray/               # генерация XRay config.json, REALITY keys
│   │   ├── agentstream/        # WebSocket hub для связи с агентами
│   │   ├── dockerctl/          # Docker API client для агента
│   │   ├── storage/            # два pool; service migrations до 9 + migrations-admin
│   │   └── middleware/
│   ├── Dockerfile
│   ├── Dockerfile.agent
│   └── go.mod                  # module github.com/vpn-project/backend, go 1.25
├── frontend/
│   ├── admin/                  # Admin UI: login, nodes, users, offerings, subscriptions
│   └── user/                   # User UI: login, offerings, payment, dashboard
├── deploy/
│   ├── docker-compose.control.yml   # VPS 1: panel + DB + Redis + NPM
│   ├── docker-compose.vpn.yml       # VPS 2+: agent + XRay + decoy
│   ├── backup/                      # контейнер pg_dump с ротацией
│   ├── log-server/                  # rsyslog + logrotate для всех сервисов
│   ├── npm/                         # инструкции по настройке NPM
│   └── k8s/minikube/                # namespace, postgres, redis, panel-api,
│                                    # admin-ui, user-ui, ingress, vpn-node, xray-wrapper
├── decoy-site/                 # маскирующий сайт
├── .github/workflows/          # ci.yml (сборка/тесты), deploy.yml (деплой по SSH)
├── .gitlab-ci.yml              # stages: test, build, deploy
└── docs/
    └── REALIZATION.md          # этот файл
```

---

## Реализовано (фазы 0–7)

- **Фундамент:** монорепо, конфигурация под режимы `panel`/`agent`, PostgreSQL + Redis, миграции, email/password auth (Argon2id + JWT), разделённые compose-файлы, Nginx Proxy Manager.
- **Управление нодами:** CRUD нод, enroll-токены, WebSocket endpoint `/api/v1/nodes/stream`, node-agent с heartbeat и реконнектом, статус online/offline в панели.
- **OAuth + Telegram:** Google OAuth 2.0 backend flow с проверкой email_verified, Telegram Login Widget verification с ограничением auth_date; Telegram не привязывается к аккаунтам по client-supplied email.
- **XRay конфиг:** генератор `config.json` (VLESS + REALITY + fallback на decoy), генерация keypair и short IDs, хранение ключей в `nodes`, отправка конфига агенту через WebSocket, агент пишет `/data/xray/config.json` и перезапускает контейнер XRay через Docker API.
- **Пользователи и устройства:** admin CRUD пользователей, устройства пользователя (авто-создание после оплаты, авто-назначение ноды по стране), UUID в XRay inbound clients, доставка конфига (VLESS URI, sing-box JSON, QR PNG, скачивание файла).
- **Тарифы и подписки:** `offerings` (страны, цена, срок, `is_available`), сидеры Германия (доступна) и Финляндия (заглушка), подписки со статусами, заглушка оплаты, `subscription_token` и публичный `GET /sub/{token}` с роутингом по User-Agent (sing-box JSON vs VLESS URI plain text).
- **Фронтенд:** User UI (логин Google/Telegram, выбор страны/тарифа, заглушка оплаты, кабинет с QR/ссылками/приложениями) и Admin UI (пользователи, подписки, ноды со статистикой, тарифы), i18n RU/EN.
- **Обсервбилити и бэкапы:** отдельный контейнер `log-server` (rsyslog + logrotate, ~1 GB лимит), метрики трафика (`traffic_stats`, агент шлёт `xray api statsquery` раз в 60 сек, admin endpoints `GET /api/v1/admin/traffic` и `/api/v1/admin/nodes/{id}/traffic`), контейнер `backup` (pg_dump с ротацией), GitHub Actions CI/CD + GitLab CI, манифесты Minikube.

## Step 2: разделение `vpn_admin` и `vpn_service` (локальные критерии завершены)

В незакоммиченном рабочем дереве присутствуют следующие реализованные компоненты:

- `storage.Storage` содержит service pool `Postgres` и admin pool `AdminPostgres`; оба участвуют в `Close` и `Ping`. `Config` связывает `ServiceDatabaseURL` с `DATABASE_URL` и `AdminDatabaseURL` с `ADMIN_DATABASE_URL`; production validation требует разные DSN и JWT secrets. Compose разделяет `DATABASE_URL`/`POSTGRES_*` для `vpn_service` и `ADMIN_DATABASE_URL`/`ADMIN_POSTGRES_*` для `vpn_admin`, а также `JWT_SECRET` и `ADMIN_JWT_SECRET`.
- `admins.Repository` работает с admin identity. Независимая admin-миграция `001_admin` создаёт `admins`, `auth_sessions` и `admin_audit_log`. Имя `auth_sessions` специально совпадает с customer-таблицей: один `auth.SessionRepository` используется с двумя разными pool. `admin_audit_log.target_id` не имеет cross-database FK.
- Customer и admin `TokenService` имеют независимые issuer/audience `vpn-user` и `vpn-admin`. В `auth.Handler` есть `AdminLogin`, `AdminRefresh`, `AdminLogout` и отдельные admin session store/repository. `server.routes` регистрирует `/api/v1/auth/admin/{login,refresh,logout}` и `/api/v1/admin/me`; `adminAuthMW` и `userAuthMW` используют соответствующие token services/repositories. Admin UI уже обращается к этим endpoints, customer auth endpoints не изменены. После upgrade старые `vpn-panel` access/refresh JWT не принимаются: все пользователи и администраторы должны войти заново. Копирование sessions сохраняет хеши, expiry и rotation/revocation records, но не old-token compatibility.
- `cmd/panel` вызывает `storage.MigratePanel(adminDSN, serviceDSN)`: сначала admin migrations, затем service БД до версии 8, копирование legacy `role=admin` identities, их sessions и audit в admin БД и только потом service migration 009. Service schema заканчивается версией **9**; 009 удаляет admin-записи из service БД и оставляет только `role=user`. Upsert по `id` обеспечивает повторяемость копирования. Безопасный rollout требует, чтобы Step 2 блокировал OAuth-only admin до установки пароля контролируемым recovery, а также admin со связанными `devices`, `subscriptions` или `legacy_subscriptions` до явного переназначения либо осознанного удаления этих ресурсов. Автоматическое или каскадное удаление таких ресурсов миграцией недопустимо.
- Backup Compose настроен на независимые dumps `vpn_service` и `vpn_admin`.

**Фактически проверено:**

- На loopback PostgreSQL прошли fresh и legacy `MigratePanel`, повторный запуск/идемпотентность, блокировка OAuth-only admin и admin с VPN-ресурсами, обнаружение одной физической БД для двух DSN и DSN со scheme `postgresql`.
- Полный `go test -race ./...` и `go vet ./...` прошли.
- Существующий локальный `vpn-step0` обновлён in place с сохранением volumes. Service schema имеет версию **9**, admin schema — **1**; admin UUID и customer UUID сохранены. Стек остаётся запущенным.
- Admin/customer passwords работают только в своём auth flow, cross-audience access отклоняется; refresh rotation и logout прошли.
- Playwright admin login и same-origin API requests прошли с нулём console errors.
- Service и admin backups восстановлены в отдельные пустые БД; число строк и версии схем совпали с источниками.

Compose mount `deploy/postgres/initdb/10-create-admin.sh` создаёт admin role/БД **только при инициализации нового пустого PostgreSQL volume**. На существующем volume необходим ручной запуск `sh /docker-entrypoint-initdb.d/10-create-admin.sh` внутри `postgres` по инструкции `deploy/README.md`, пока `POSTGRES_USER`/`POSTGRES_DB` ещё идентифицируют существующие legacy role/БД. Смена этих значений на `vpn_service` не переименовывает legacy-объекты и не создаёт service role/БД на старом volume; если рабочая БД остаётся `vpn`, то же имя сохраняется в `POSTGRES_DB` и `DATABASE_URL`. Скрипт создаёт только admin role/БД и не заменяет `MigratePanel`. Локальный in-place upgrade `vpn-step0` выполнен с сохранением volumes, стек остаётся запущенным; реальные VPS не изменялись.

## В работе (фаза 8)

- [x] Абстракция `payments.Provider` и stub-реализация (`backend/internal/payments/`).
- [x] Skeleton для [platega.io](https://platega.io/en) (`backend/internal/payments/platega.go`).
- [x] Конфигурация провайдера через env: `PAYMENT_PROVIDER`, `PLATEGA_API_KEY`, `PLATEGA_ENDPOINT`.
- [ ] Реальные HTTP-вызовы к platega.io API (нужен API ключ и документация).
- [ ] UI: страница оплаты с редиректом на платёжный шлюз и обработка callback/webhook.
- [ ] Редактирование цен и описаний тарифов в админке.
- [ ] Ограничение количества устройств на подписку.
- [ ] Уведомления об окончании подписки.

---

## API

### Auth

```text
POST /api/v1/auth/register          # первый админ (email/password)
POST /api/v1/auth/login             # customer email/password, audience vpn-user
POST /api/v1/auth/google            # customer Google OAuth
POST /api/v1/auth/telegram          # customer Telegram Login
POST /api/v1/auth/refresh           # customer refresh rotation
POST /api/v1/auth/logout            # отзыв customer refresh token
POST /api/v1/auth/admin/login       # admin identity из vpn_admin, audience vpn-admin
POST /api/v1/auth/admin/refresh     # admin refresh rotation в admin БД
POST /api/v1/auth/admin/logout      # отзыв admin refresh token
```

### Admin

```text
GET  /api/v1/admin/me               # текущий admin через adminAuthMW + AdminOnly
GET  /api/v1/admin/dashboard        # обзор: пользователи, подписки, трафик
GET  /api/v1/admin/traffic          # статистика трафика
GET  /api/v1/admin/nodes/{id}/traffic  # трафик конкретной ноды

GET/POST          /api/v1/nodes
GET/DELETE        /api/v1/nodes/{id}
PUT               /api/v1/nodes/{id}/config

GET/POST          /api/v1/users
GET/PUT/DELETE    /api/v1/users/{id}
POST              /api/v1/users/{id}/status
POST              /api/v1/users/{id}/devices

GET/POST          /api/v1/offerings
PUT/DELETE        /api/v1/offerings/{id}

GET               /api/v1/subscriptions
GET/POST          /api/v1/subscriptions/{id}
POST              /api/v1/subscriptions/{id}/pay   # заглушка оплаты
```

### User

```text
GET  /api/v1/me                     # профиль + подписка + устройства

GET              /api/v1/me/devices
DELETE           /api/v1/me/devices/{id}
GET  /api/v1/me/devices/{id}/config  # VLESS URI + sing-box JSON
GET  /api/v1/me/devices/{id}/qr      # PNG QR-код
GET  /api/v1/me/devices/{id}/file?format=vless|sing-box

GET  /api/v1/client-apps             # ссылки на клиентские приложения
```

### Публичная подписка и агенты

```text
GET /sub/{token}                    # конфиг по токену подписки (без auth),
                                    # формат по User-Agent: sing-box JSON или VLESS URI
WS  /api/v1/nodes/stream            # WebSocket для node-agent
```

---

## База данных

Миграции разделены на `backend/internal/storage/migrations/` (service, итоговая версия **9**) и `backend/internal/storage/migrations-admin/` (admin, версия 1). Legacy service БД сначала доводится до 8, затем `MigratePanel` копирует admin identities/sessions/audit и лишь после этого service 009 удаляет их из старого контура.

В `vpn_service`: customer `users` и `auth_sessions`, `nodes` (REALITY ключи, токены), `offerings`, `subscriptions` (со `subscription_token`), `devices` (VLESS UUID), `traffic_stats` и оставшийся customer `audit_log`. В `vpn_admin`: `admins`, одноимённая admin-side `auth_sessions` для общего `SessionRepository` и `admin_audit_log`; FK существуют только внутри соответствующей БД, cross-database FK нет.

---

## Безопасность

- Panel API только по HTTPS через Nginx Proxy Manager + Let's Encrypt.
- node-agent подключается к панели исходящим WSS, предъявляет токен.
- XRay gRPC API слушает только `127.0.0.1` внутри VPN-ноды.
- Firewall VPS 1: публично только `22/TCP` (SSH ключ), `80/TCP`, `443/TCP`; NPM admin `81/TCP` доступен через `127.0.0.1` и SSH tunnel.
- Firewall VPS 2+: только `22/TCP` (SSH ключ), `443/TCP`, `443/UDP`.
- OAuth/Telegram проверяются на backend.
- Секреты в `.env` / Docker secrets, не в git.
- Все сервисы запущены в контейнерах, на хосте только Docker.

---

## Быстрый старт

```bash
# VPS 1 — control plane
cd deploy
cp .env.example .env
# Заменить все secrets в .env.
docker compose -f docker-compose.control.yml up -d

# VPS 2 — VPN node
cat > .env <<EOF
PANEL_URL=https://panel.example.com
NODE_TOKEN=<enroll-token-from-admin-panel>
NODE_PUBLIC_IP=<this-vps-public-ip>
EOF
docker compose -f docker-compose.vpn.yml up -d
```

Kubernetes (minikube): `deploy/k8s/minikube/` — `kubectl apply` в порядке: namespace → postgres, redis → panel-api → admin-ui, user-ui → ingress.

---

## Следующий шаг

Локальные критерии Step 2 завершены: PostgreSQL integration, `go test -race ./...`, `go vet ./...`, раздельные admin/customer API/UI flows, in-place upgrade `vpn-step0` и backup/restore обеих БД проверены. Стек остаётся запущенным. Реальные VPS не изменялись; production rollout планируется отдельно после inventory и backup.

Следующий этап — фаза 8: реальная интеграция platega.io, лимиты/уведомления и расширение метрик.
