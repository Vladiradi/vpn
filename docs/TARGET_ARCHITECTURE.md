# Целевая архитектура VPN-сервиса

> Статус: предложение для поэтапной реализации. Документ составлен по исходному коду репозитория; состояние действующих VPS и production-конфигурации не проверялось.
>
> Актуализация Step 2: **локальные критерии завершены**. Loopback PostgreSQL integration, блокировки edge cases, `go test -race ./...` и `go vet ./...` прошли. Локальный `vpn-step0` обновлён in place с сохранением volumes; схемы service 9/admin 1, раздельная auth, UI login, refresh/logout и восстановление обоих backups проверены. Стек остаётся запущенным. Реальные VPS не изменялись; подробности приведены в разделе 14.
>
> Актуализация Step 3: **локальный критерий завершён**. Двухконтейнерная нода без Docker socket, протокол revision/hash с applied/failed ack и last-known-good проверены полными Go/storage-тестами и изолированным E2E, включая отказ реального запуска candidate с сохранением прежней рабочей конфигурации. Production и реальные VPS не изменялись, `vpn-step0` в рамках Step 3 не трогали; Step 4 не начат. Внешние REALITY client/TLS/HTTPS fallback-пробы остаются задачей Step 7; подробности приведены в разделе 14.
>
> Актуализация модели: **VPN-ключ создаёт сам пользователь через веб-кабинет**, а администратор только просматривает пользователей, ключи и их состояние. Сейчас разрешён один активный ключ на пользователя; лимит в будущем станет свойством тарифа. Первая и пока единственная доступная локация — одна заранее подготовленная FI VPS. Control plane объединяет frontend и backend в одном контейнере `panel`, использует один PostgreSQL-контейнер с двумя базами и отдельный `log-server`; VPN-трафик остаётся на отдельных заменяемых нодах.

## 1. Цель

Получить одну центральную точку управления и независимые VPN-ноды:

- один домен панели для администраторов и пользователей;
- один Go API, без разделения на микросервисы;
- один PostgreSQL-сервер с двумя логическими базами: `vpn_admin` и `vpn_service`;
- VPN-трафик не проходит через VPS с панелью;
- отдельные VPN-ноды в доступных пользователю локациях; первая и пока единственная локация — одна FI VPS;
- дополнительные локации и ноды добавляются конфигурацией без изменения пользовательского provisioning-контура;
- опциональный каскад `Россия → Финляндия` остаётся возможным будущим расширением, но не входит в первую версию;
- на каждой VPN-ноде ровно два функциональных контейнера: `vpn-node` и `decoy-site`;
- per-client UUID, трафик, сроки и выдача VLESS/QR — по модели 3x-ui, но жизненный цикл ключа принадлежит пользователю, а административный просмотр клиентов — read-only;
- Docker Compose для первой production-версии, архитектура без препятствий для последующего переноса в Kubernetes;
- ноды продолжают обслуживать последнюю подтверждённую конфигурацию при временной недоступности панели.

Главное упрощение: **не переписывать проект с нуля и не вводить микросервисы**. В репозитории уже есть отдельные `panel`, `node-agent`, генератор XRay и два Compose-стека. Требуется укрепить и развить эту основу.

---

## 2. Что уже есть и что отличается от цели

### 2.1. Полезная существующая основа

- Центральный API: `backend/cmd/panel/main.go`.
- Отдельный агент ноды: `backend/cmd/agent/main.go`.
- Исходящее WebSocket-подключение агента к панели, поэтому на ноде не нужен открытый управляющий порт.
- Генератор VLESS + TCP + REALITY: `backend/internal/xray/config.go`.
- Модель `devices`, фактически соответствующая VPN-клиенту 3x-ui: UUID, владелец, нода, отзыв.
- Генерация VLESS URI, sing-box fragment, QR и публичной подписки.
- Раздельные Compose-файлы для панели и ноды.
- Next.js admin/user приложения и базовые UI-компоненты.

### 2.2. Главные отличия от требуемой схемы

| Область | Сейчас в репозитории | Целевое состояние |
|---|---|---|
| Панель | Отдельные `panel-api`, admin/user frontend | Один домен и один контейнер `panel`: единый `panel-web` с `/admin` и `/app` плюс Go API; процессы работают под явным supervisor с общим healthcheck |
| Базы | `vpn_admin`/`vpn_service`, отдельные pool/DSN/миграции и composition root; локальный Step 2 завершён, включая in-place upgrade `vpn-step0` и restore обеих БД | Один PostgreSQL-контейнер с двумя базами; контролируемый rollout того же контура на реальные VPS после inventory и backup; реальные VPS пока не изменены |
| Логи | На control VPS уже есть отдельный `log-server`; на ноде stdout/stderr с Docker rotation | `log-server` остаётся отдельным обязательным сервисом control VPS; на VPN-ноду отдельный log-server не добавляется |
| Нода | Локально ровно два Compose-сервиса: `vpn-node` (agent + pinned XRay 26.11.9) и `decoy-site`; опубликован только `443/tcp`, логи в stdout с Docker rotation | Тот же контур на реальных VPS после отдельного контролируемого rollout; production пока не изменён |
| Управление XRay | Локально agent запускает и перезапускает XRay как дочерний процесс; Docker socket и Docker CLI отсутствуют | Агент управляет XRay как дочерним процессом внутри `vpn-node` без Docker API |
| Страны | `FindByCountry` игнорирует страну | Сначала одна доступная FI-локация; затем выбор только среди включённых и online-нод нужной страны с учётом capacity/drain |
| Каскад | Только `freedom` direct outbound | Не входит в первую версию; отдельная модель маршрута entry → exit может быть добавлена после прямых нод |
| 3x-ui | Админка управляет аккаунтами, нодами и тарифами; self-service `CreateForMe` сейчас отклоняется | Пользователь сам создаёт и перевыпускает свой ключ, видит UUID, лимиты, QR и статистику; админский экран клиентов только читает метаданные и состояния |
| Decoy | Минимальный реальный статический сайт и nginx реализованы, внутренняя связность проверена локально; внешний fallback ещё не проверен | Версионируемый сайт и nginx-конфигурация на каждой ноде; внешние REALITY/fallback-пробы в Step 7 |

**Вывод:** это эволюция текущего кода, а не новый проект.

---

## 3. Целевая общая схема

```mermaid
flowchart LR
    Admin[Администратор] -->|HTTPS: read-only просмотр| Domain[panel.example.com]
    User[Пользователь] -->|HTTPS: вход и self-service| Domain

    subgraph CP[VPS Control Plane — без VPN-трафика]
        NPM[Nginx Proxy Manager\n80/443]
        Panel[panel\nNext.js /admin и /app + Go API]
        PG[(PostgreSQL 16\nодин контейнер)]
        ADB[(vpn_admin)]
        SDB[(vpn_service)]
        Logs[log-server\nотдельный контейнер]
        Backup[backup\npg_dump обеих БД]

        Domain --> NPM
        NPM --> Panel
        Panel --> ADB
        Panel --> SDB
        ADB --- PG
        SDB --- PG
        Panel -. syslog .-> Logs
        Backup --> PG
    end

    subgraph FI[VPS Финляндия — первая direct-нода]
        FINode[vpn-node\nnode-agent + XRay]
        FISite[decoy-site\nnginx]
        FINode --- FISite
    end

    Future[Будущие VPS и локации] -. тот же интерфейс agent .-> NPM
    FINode -. Исходящий WSS .-> NPM

    VPNClient[VPN-клиент пользователя] == VLESS + REALITY ==> FINode
    FINode --> Internet[Интернет]
```

### Основные правила

1. **Control plane не является VPN-нодой.** На нём нет XRay и пользовательского VPN-трафика.
2. **Только панель работает с PostgreSQL.** Ноды не получают строки подключения к БД.
3. **Ноды сами подключаются к панели по WSS.** Панель не подключается к SSH или Docker API нод.
4. **Пользовательский VPN login и вход в панель — разные вещи.** Веб-аутентификация происходит в панели по email/password, Google или Telegram; VPN-аутентификация — по UUID в VLESS на ноде.
5. **VPN-ключ создаёт сам пользователь.** Администратор не создаёт, не редактирует и не получает материалы подключения чужих ключей; его клиентский UI и API доступны только на чтение.
6. **Пользователь видит только свои данные.** Чужие пользователи, UUID, QR, subscription tokens и конфигурации ему недоступны.
7. **На ноду не передаются identity пользователя.** Email, password hash, Google/Telegram identity и веб-сессии остаются на control plane; XRay получает только технические UUID и параметры своей конфигурации.
8. **Нода не запрашивает панель при каждом VPN-подключении.** Она получает полный список разрешённых UUID заранее и проверяет его локально в XRay.
9. **Пользователь не видит внутренний инвентарь.** Он видит только доступные локации и собственный endpoint подключения, но не список VPS, agent credentials, REALITY private keys или управляющие параметры.
10. **Ключ не считается рабочим до `applied`.** Панель может сохранить desired-состояние сразу, но VLESS URI/QR/config выдаются как активные только после подтверждения revision, содержащей этот UUID.
11. **Финляндия — первая direct-нода, а не зашитый частный случай.** Добавление ноды или локации использует тот же provisioning/sync интерфейс; FI позже может также стать exit-нодой опционального каскада.

---

## 4. Control Plane

### 4.1. Контейнеры на центральном VPS

| Контейнер | Назначение | Публичный доступ |
|---|---|---|
| `npm` | TLS, единый домен, reverse proxy, WebSocket | `80/tcp`, `443/tcp` |
| `panel` | Единый Next.js `panel-web` (`/admin`, `/app`) и Go API в одном контейнере | Только через NPM |
| `postgres` | Две базы в одном PostgreSQL 16: `vpn_admin` и `vpn_service` | Нет; только внутренняя Docker-сеть |
| `log-server` | Централизованные логи control VPS и ротация | Нет; syslog только на loopback/внутреннем контуре |
| `backup` | Резервное копирование обеих БД | Нет |

`panel` — целевой единый deployment unit, а не описание текущего Compose. Multi-stage image содержит Next.js standalone и Go binary; оба процесса запускаются под небольшим supervisor от nonroot-пользователя, а healthcheck проверяет и UI, и API. Внутреннее API-соединение идёт через loopback, снаружи остаётся один upstream у NPM. Это сознательно связывает релизы frontend/backend и требует проверки восстановления обоих процессов, но убирает отдельные `admin-ui`, `user-ui` и `panel-api` сервисы.

Redis в целевом минимальном контуре отсутствует: сейчас он обязателен при запуске, но фактически используется только для PING. Прежде чем удалять сервис из Compose, нужно убрать эту кодовую зависимость. Отдельный `log-server` на control VPS сохраняется по требованию владельца. На двухконтейнерную VPN-ноду он не переносится: там остаются stdout/stderr и Docker `local` logging driver с ротацией.

### 4.2. Единая точка входа

```text
https://panel.example.com/admin        — read-only просмотр клиентов администратором
https://panel.example.com/admin/login  — вход администратора
https://panel.example.com/app          — пользовательский кабинет и self-service ключи (Step 4)
https://panel.example.com/login        — вход пользователя: email/password, Google или Telegram
https://panel.example.com/api/v1/...   — API
https://panel.example.com/sub/{token}  — публичная VPN-подписка
wss://panel.example.com/api/v1/nodes/stream — подключение node-agent
```

Один домен не означает одинаковые права. Для admin и user используются разные auth endpoints, разные JWT audience/type и разные серверные middleware. Администратор не должен входить через непроверенную привязку Telegram/Google к email.

### 4.3. Почему модульный монолит

Go API внутри `panel` сохраняет простые транзакции внутри сервисной БД, простой Compose и простую отладку. Разделение делается на уровне Go-пакетов и двух БД, а не через сетевые микросервисы. Масштабировать панель горизонтально на первом этапе не требуется.

---

## 5. Две PostgreSQL-базы

Используем **один PostgreSQL-контейнер, две базы, двух отдельных DB-пользователей**. Это дешевле в обслуживании, чем два сервера PostgreSQL, и соответствует требованию разделения данных. Позже любую БД можно вынести на другой сервер, изменив DSN.

### 5.1. `vpn_admin`

Только identity и безопасность административного контура:

```text
admins
  id, email, password_hash, status, totp_secret, created_at, updated_at

auth_sessions                 -- физическое имя сохранено и в admin БД
  id, user_id, refresh_token_hash, expires_at,
  created_at, revoked_at, replaced_by
  user_id -> admins.id         -- FK только внутри vpn_admin

admin_audit_log
  id, actor_admin_id, action, target_type, target_id, payload_json, created_at
  actor_admin_id -> admins.id  -- FK только внутри vpn_admin
```

Таблица намеренно называется `auth_sessions`, а не `admin_sessions`: общий `auth.SessionRepository` создаётся дважды, с customer pool и с admin pool, и без изменений работает с одинаковой схемой сессий в обеих БД. Между базами не должно быть внешних ключей. `target_id` в `admin_audit_log` — обычный UUID без FK к сущности из `vpn_service`.

### 5.2. `vpn_service`

Пользователи и всё, что необходимо для предоставления VPN:

```text
users                        -- после service 009 только role = 'user'
  id, email, status, created_at, updated_at

auth_sessions                -- customer refresh sessions
  id, user_id, refresh_token_hash, expires_at,
  created_at, revoked_at, replaced_by
  user_id -> users.id         -- FK только внутри vpn_service

oauth_identities
  id, user_id, provider, provider_subject, created_at

nodes
  id, name, country_code, region, public_host, public_ip,
  enabled, status, capacity,
  reality_dest, reality_private_key, reality_public_key, reality_short_ids,
  decoy_host,
  enroll_token_hash, agent_credential_hash,
  desired_revision, applied_revision, last_config_error,
  last_seen_at, created_at, updated_at

routes
  id, name, entry_node_id, exit_node_id,
  mode,                 -- full | split_ru
  enabled,
  internal_client_uuid, -- отдельный UUID для связи entry → exit
  created_at, updated_at

devices                  -- «VPN-ключ» в кабинете; read-only «клиент» у администратора
  id, user_id, subscription_id, node_id, route_id,
  name, uuid, protocol,
  enabled, expires_at, traffic_limit_bytes,
  total_traffic_bytes, last_activity_at,
  provisioning_status,   -- pending | active | failed | revoking
  activated_revision,
  created_at, updated_at, revoked_at

offerings
  id, name, country_code, region, route_id,
  duration_months, price_rubles, traffic_limit_bytes,
  max_keys,              -- сейчас эффективное значение = 1
  is_active, is_available, created_at, updated_at

subscriptions
  id, user_id, offering_id, subscription_token,
  status, started_at, expires_at, total_traffic_bytes,
  max_keys,              -- снимок лимита тарифа на срок подписки
  created_at, updated_at

traffic_stats
  id, device_id, node_id, ts, uplink, downlink
```

### 5.3. Семантика клиента

`devices.node_id` — **точка подключения клиента**:

- для прямого подключения это FI или DE;
- для каскада это RU;
- `devices.route_id = NULL` означает direct;
- заполненный `route_id` означает маршрут `entry → exit`.

Действие клиента определяется совместно:

```text
client.enabled
AND client.revoked_at IS NULL
AND user.status = active
AND subscription активна, если клиент связан с подпиской
AND сейчас < эффективный expires_at
AND израсходованный трафик < эффективный лимит
AND нода и маршрут включены
```

При изменении любого условия панель обязана увеличить revision конфигурации и удалить UUID из XRay после синхронизации.

Self-service не означает произвольный доступ к provisioning:

- пользователь не передаёт `node_id`, UUID, срок или лимиты: панель сама выбирает допустимую ноду по локации подписки и вычисляет effective limits;
- активация подписки даёт право создать ключ, но сама ключ не создаёт;
- текущий effective `max_keys = 1` действует глобально на пользователя, а не на каждую локацию;
- создание выполняется в транзакции с сериализацией по пользователю, поэтому параллельные запросы не могут обойти лимит; схема `devices` при этом допускает несколько строк и не требует перестройки при будущем увеличении тарифного лимита;
- повторный запрос создания при существующем активном слоте возвращает текущий ключ, а не создаёт второй;
- собственный отзыв/перевыпуск доступен только владельцу; после отзыва можно создать новый UUID в том же слоте;
- `pending` или `failed` ключ не выдаётся как рабочий: URI/QR/config становятся доступны только после `applied` revision, содержащей его UUID;
- истечение оплаченного срока и превышение трафика применяются сервером независимо от действий в UI.

### 5.4. Упорядоченная миграция Step 2

Единая точка безопасного обновления — `storage.MigratePanel(adminDSN, serviceDSN)`; оба DSN обязательны и должны указывать на разные БД. Порядок операций зафиксирован в коде:

1. `MigrateAdminUp(adminDSN)` применяет независимый набор `migrations-admin` (версия 1) и создаёт `admins`, `auth_sessions`, `admin_audit_log`.
2. `MigrateServiceToVersion8(serviceDSN)` доводит legacy service БД только до границы копирования — версии 8, но не применяет 009 раньше времени.
3. В repeatable-read snapshot service БД и транзакции admin БД последовательно копируются `users WHERE role='admin'` → `admins`, их `auth_sessions` и их записи `audit_log` → `admin_audit_log`. `ON CONFLICT (id) DO UPDATE` делает повторный запуск идемпотентным.
4. Только после commit в admin БД `MigrateUp(serviceDSN)` применяет остальные service-миграции. **На момент завершения admin-split в Step 2** итоговая service-версия — **9**. `009_split_admin_identity.up.sql` удаляет из service БД admin identities, их sessions и audit, затем ограничивает `users_role_check` значением `user`; customer users/sessions/audit и VPN UUID не затрагиваются.

**Текущая версия после Step 3:** `MigrateUp` дополнительно применяет `010_node_config_sync.up.sql`, поэтому актуальная service-схема — **10**. Schema 9 здесь и в историческом статусе Step 2 описывает именно завершённый admin-split, а не текущую верхнюю версию миграций; fresh и legacy service БД теперь проверяются на schema 10.

До destructive 009 обязательны две предварительные проверки legacy admin-записей:

- OAuth-only admin без `password_hash` блокирует Step 2. Сначала нужно установить пароль через контролируемую процедуру восстановления с проверкой владения учётной записью; customer OAuth/Telegram endpoints не предоставляют admin-доступ и не заменяют recovery.
- Admin, владеющий строками в `devices`, `subscriptions` или `legacy_subscriptions`, блокирует Step 2. Эти ресурсы необходимо явно переназначить выбранному customer либо осознанно удалить отдельной контролируемой операцией. Миграция не должна молча удалять их напрямую или через `ON DELETE CASCADE`.

После устранения причины блокировки `MigratePanel` запускается повторно. Нельзя запускать `MigrateUp(serviceDSN)` напрямую на legacy БД с администраторами: это пропустит копирование, а 009 удалит admin-записи. Down-миграция 009 лишь снова разрешает роль `admin`; она не возвращает удалённые строки в service БД — они остаются в `vpn_admin`.

Разделение audience намеренно делает старые `vpn-panel` access/refresh JWT несовместимыми с новыми `vpn-user`/`vpn-admin`: после upgrade все пользователи и администраторы проходят аутентификацию заново. Копирование admin `auth_sessions` сохраняет refresh-token hashes, expiry и rotation/revocation metadata (`revoked_at`, `replaced_by`), но не делает старые refresh tokens пригодными для нового контура.

### 5.5. Инициализация БД в Compose

Compose использует независимые service credentials/DSN (`POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB=vpn_service`, `DATABASE_URL`) и admin credentials/DSN (`ADMIN_POSTGRES_USER`, `ADMIN_POSTGRES_PASSWORD`, `ADMIN_POSTGRES_DB=vpn_admin`, `ADMIN_DATABASE_URL`). JWT-секреты тоже раздельные: `JWT_SECRET` и `ADMIN_JWT_SECRET`. Значение `vpn_service` относится к новой установке; существующая service БД сохраняет своё имя до отдельной явной операции переименования.

На **новом пустом** `pgdata` официальный PostgreSQL entrypoint создаёт service role/БД, после чего `deploy/postgres/initdb/10-create-admin.sh` создаёт отдельные admin role/БД. Каталог initdb выполняется **только для нового volume**. На существующем volume admin role/БД создаются однократно вручную тем же смонтированным скриптом. **До завершения этого запуска `POSTGRES_USER`/`POSTGRES_DB` должны по-прежнему идентифицировать существующие legacy role/БД**, поскольку скрипт подключается к ним через `psql`; предварительно менять их на `vpn_service` нельзя.

```bash
cd deploy
# POSTGRES_USER/POSTGRES_DB всё ещё указывают на существующие legacy role/БД.
docker compose -f docker-compose.control.yml up -d postgres
docker compose -f docker-compose.control.yml exec postgres \
  sh /docker-entrypoint-initdb.d/10-create-admin.sh
```

Скрипт идемпотентен по имени admin role/БД и не сбрасывает существующие пароли. На существующем volume смена service `POSTGRES_USER`/`POSTGRES_DB` на `vpn_service` не переименовывает legacy-объекты и не создаёт service role/БД. Если рабочая БД называется `vpn`, `POSTGRES_DB=vpn` и `DATABASE_URL=.../vpn` сохраняются на время upgrade; initdb создаёт только admin role/БД и не заменяет `MigratePanel`. Полный `docker compose -f docker-compose.control.yml up -d` допустим только после настройки обоих DSN на существующие БД и выполнения предусловий раздела 5.4. Локальный `vpn-step0` обновлён in place с сохранением volumes и остаётся запущенным; реальные VPS не изменялись.

---

## 6. VPN-нода: ровно два контейнера

```text
┌──────────────────────────── VPS ноды ────────────────────────────┐
│                                                                  │
│  ┌──────────────────────── vpn-node ──────────────────────────┐  │
│  │ node-agent (Go, PID 1 / supervisor)                        │  │
│  │   • WSS к панели                                            │  │
│  │   • получает desired config + revision                      │  │
│  │   • атомарно записывает и проверяет config                  │  │
│  │   • запускает/перезапускает XRay                            │  │
│  │   • отправляет applied/failed acknowledgement               │  │
│  │   • собирает XRay stats                                     │  │
│  │                                                             │  │
│  │ XRay-core (дочерний процесс, не отдельный контейнер)        │  │
│  │   • VLESS + REALITY :443/tcp                                │  │
│  │   • local StatsService :10085                               │  │
│  │   • direct или cascade outbound                             │  │
│  └───────────────────────┬─────────────────────────────────────┘  │
│                          │ fallback по внутренней Docker-сети     │
│  ┌───────────────────────▼─────────────────────────────────────┐  │
│  │ decoy-site: nginx + версионируемый статический сайт :80     │  │
│  └─────────────────────────────────────────────────────────────┘  │
│                                                                  │
│  Публично: 443/tcp. PostgreSQL, StatsService и agent health наружу│
│  не публикуются. Docker socket в контейнер не монтируется.        │
└──────────────────────────────────────────────────────────────────┘
```

### Почему agent и XRay объединяются

Локальная реализация Step 3 устранила прежнюю привилегированную интеграцию с `/var/run/docker.sock` и одновременно выполнила требование о двух контейнерах. Agent является небольшим supervisor-процессом: корректно обрабатывает сигналы, перезапускает только XRay и не требует прав root на Docker-хосте.

Это сознательное исключение из правила «один процесс на контейнер» ради простой и безопасной эксплуатации ноды. В Kubernetes те же два контейнера естественно становятся двумя контейнерами одного Pod.

### Сеть

Вместо прежнего `network_mode: host` для всех сервисов Compose ноды использует внутреннюю сеть:

- `vpn-node` публикует только `443:443/tcp`;
- `decoy-site` доступен как `decoy-site:80` только во внутренней сети Compose;
- agent и XRay общаются с StatsService через `127.0.0.1:10085` внутри `vpn-node`;
- agent хранит последнюю рабочую конфигурацию в небольшом named volume.

---

## 7. Синхронизация панели и нод

Панель уже автоматически отправляет initial full config snapshot после `hello` в `backend/internal/agentstream/handler.go` и повторяет синхронизацию после reconnect. Этот существующий поток сохранён в Step 3; параллельный второй push не добавляется.

### Протокол, локально реализованный в Step 3

```mermaid
sequenceDiagram
    participant A as node-agent
    participant P as panel-api
    participant DB as vpn_service
    participant X as XRay

    A->>P: WSS hello + node credential
    P->>DB: Проверить ноду и desired_revision
    P->>A: full config snapshot + revision + hash
    A->>A: Записать во временный файл, проверить hash
    A->>X: xray run -test -config ...
    alt Конфигурация валидна
        A->>X: Проверить реальный запуск candidate и применить конфигурацию
        A->>A: Сохранить last-known-good
        A->>P: applied(revision, hash)
        P->>DB: applied_revision = desired_revision
    else Ошибка
        A->>P: failed(revision, ошибка)
        A->>X: Оставить предыдущую рабочую конфигурацию
        P->>DB: Сохранить last_config_error
    end
```

Требования:

- полный snapshot вместо неотслеживаемых частичных изменений;
- `desired_revision` и `applied_revision` в БД;
- обязательный первый snapshot после `hello`;
- повторная синхронизация после reconnect;
- acknowledgement об успехе/ошибке;
- атомарная запись, `xray run -test` и проверка реального запуска candidate до смены active;
- идемпотентность: повтор той же revision/hash не должен перезапускать XRay;
- последняя рабочая конфигурация сохраняется при падении панели;
- удаление клиента становится подтверждённым только после `applied`, а не после записи в PostgreSQL.

Если панель недоступна, старые клиенты продолжают работать, но новые клиенты не появляются и отзыв UUID задерживается до reconnect. Это осознанный компромисс независимой ноды.

---

## 8. Потоки подключения

### 8.1. Self-service ключа на прямой FI-ноде

```text
1. Пользователь регистрируется или входит в кабинет через email/password, Google либо Telegram.
2. Панель проверяет active user, активную неистёкшую подписку с неисчерпанным трафиком и effective max_keys.
3. Пользователь нажимает «Создать ключ»; при первой версии доступна только FI, выбирать конкретную VPS он не может.
4. Панель в транзакции сериализует создание по пользователю, выбирает enabled online FI-ноду с capacity и создаёт UUID/device в состоянии pending.
5. Provisioning service строит полный snapshot, сохраняет новую desired revision/hash и отправляет её по существующему WSS.
6. Agent проверяет candidate и реальный запуск XRay, затем отправляет applied либо failed.
7. Только applied revision, содержащая новый UUID, переводит ключ в active. При failed/offline кабинет показывает ожидание или ошибку, а не рабочий QR.
8. Владелец получает VLESS URI, QR, config download и subscription link; публичная подписка также не включает pending/failed ключ.
9. Клиент подключается к публичному IP FI-ноды:443; XRay проверяет REALITY и UUID локально.
10. FI-нода отправляет трафик напрямую через freedom outbound и передаёт статистику панели.
11. Кабинет показывает владельцу локацию, активность, потреблённый трафик/лимит, тариф и окончание оплаченного срока.
```

Повторный HTTP request и reconnect не должны создавать второй ключ или второй независимый push-контур. Pending-синхронизация повторяется контролируемо, а сохранённый initial push после `hello` остаётся механизмом восстановления. При отзыве UI показывает `revoking`, пока нода не подтвердила конфигурацию без UUID; после reconnect удаление обязано примениться.

Пользователь видит страну и собственный endpoint подключения, но не внутренние токены, приватные REALITY-ключи, инвентарь VPS и управляющие параметры ноды. Активация подписки сама по себе не создаёт ключ. До появления реальных платежей production допускает только перенесённые или специально выданные тестовые активные подписки; dev payment stub не является способом коммерческой выдачи доступа.

### 8.2. Возможное будущее расширение: каскад Россия → Финляндия

Этот сценарий не входит в первую FI-версию и не является обязательным gate для дополнительных прямых локаций. Он реализуется только отдельным решением после стабильной self-service модели.

```text
Клиент
  │ VLESS + REALITY, пользовательский UUID
  ▼
RU entry XRay
  │ VLESS + REALITY, отдельный служебный UUID маршрута
  ▼
FI exit XRay
  │ freedom
  ▼
Интернет
```

Конфигурация RU:

- обычный публичный VLESS+REALITY inbound с UUID пользователей;
- VLESS+REALITY outbound на FI;
- отдельный служебный UUID, не принадлежащий пользователю;
- routing rules, направляющие пользовательский inbound в FI outbound.

Конфигурация FI:

- существующий VLESS+REALITY inbound;
- служебный UUID маршрута добавлен отдельно от пользовательских UUID;
- direct `freedom` outbound;
- нормальные прямые клиенты FI продолжают работать независимо.

Клиент получает **только адрес и REALITY-параметры RU**. Служебный UUID и внутренние параметры FI ему не выдаются.

### 8.3. `full` и `split_ru`

В модели маршрута закладываются два режима:

- `full`: весь трафик клиента идёт RU → FI. Это первый и самый простой вариант для проверки каскада.
- `split_ru`: российские назначения выходят напрямую с RU, остальной трафик идёт RU → FI.

`split_ru` реализуется вторым подэтапом, после стабильного `full`: потребуются geoip/geosite-правила, проверка DNS и тесты утечек маршрутизации. Нельзя считать split-режим готовым только потому, что JSON принят XRay.

### 8.4. Учёт трафика каскада

Основной per-client учёт выполняется на RU по пользовательскому UUID. На FI виден агрегированный трафик служебного UUID маршрута. Складывать эти значения как потребление одного клиента нельзя — это двойной учёт.

---

## 9. Пользовательский self-service и read-only админка

Из 3x-ui берутся per-client модель и понятное представление UUID, expiry, traffic quota, online/activity, QR/share/subscription и статистики. Не переносится предположение, что администратор вручную создаёт и настраивает клиентов: владельцем жизненного цикла ключа является пользователь.

Мы развиваем существующие Next.js и Go API, а не переносим 3x-ui целиком. Если позже потребуется копирование исходного кода 3x-ui, необходимо отдельно учесть его GPL-3.0 license.

### 9.1. Пользовательский кабинет `/app`

1. **Регистрация и вход**
   - email/password, Google и Telegram;
   - customer JWT/session остаются отдельными от admin auth;
   - пользователь не получает доступ к `/admin` и чужим ресурсам.

2. **Мой ключ — центральный экран**
   - при отсутствии активной подписки показываются доступные тарифы, а не кнопка обхода оплаты;
   - при активной подписке и пустом слоте доступна кнопка «Создать ключ»;
   - в первой версии показывается только FI и действует один глобальный слот ключа;
   - пользователь не выбирает VPS и не передаёт управляющие параметры ноды;
   - повторные запросы возвращают существующий ключ, а не создают дополнительный.

3. **Данные только владельца**
   - имя ключа и публичная локация;
   - `pending/active/failed/revoking/revoked` и понятная ошибка синхронизации;
   - тариф, статус и окончание оплаченного срока;
   - использованный трафик, лимит, остаток и последняя активность;
   - VLESS URI, QR, config download и subscription link только после подтверждения `applied`;
   - авторизованные QR/file responses не должны требовать незащищённого помещения JWT в URL;
   - отзыв и последующее перевыпускание собственного ключа, без доступа к чужим ключам.

4. **Никакого чужого контента**
   - нет списка других пользователей и их UUID;
   - нет внутреннего списка нод, agent credentials или REALITY private keys;
   - subscription link является отдельным bearer-secret владельца, не раскрывается администратору и ротируется при отзыве/перевыпуске.

### 9.2. Административный `/admin`: только наблюдение

Центральный экран «Клиенты» показывает всех пользователей и их ключи:

- поиск и фильтры по владельцу, UUID, локации и состоянию;
- владелец, публичная локация, статус ключа и подписки;
- срок, лимит, трафик и последняя активность;
- desired/applied revision и последняя ошибка sync;
- агрегированные counts и трафик на Dashboard.

В клиентском административном UI и API отсутствуют create/edit/enable/disable/revoke, reset traffic, rotate UUID, ручное создание пользователей, ручная активация подписок и выдача VLESS URI/QR/config/subscription token. Администратор не меняет клиентские данные: только читает. Эксплуатационное добавление нод и настройка тарифов не превращаются в операции над клиентскими ключами и не входят в этот экран.

### 9.3. Целевой API и границы владения

Пользовательский контур развивает существующие `/me/devices` routes; UI называет их ключами:

```text
GET    /api/v1/me/devices
POST   /api/v1/me/devices                    -- идемпотентный get-or-create своего слота
DELETE /api/v1/me/devices/{id}               -- отзыв только своего ключа
GET    /api/v1/me/devices/{id}/config        -- только владелец и active/applied ключ
GET    /api/v1/me/devices/{id}/qr            -- только владелец и active/applied ключ
GET    /api/v1/me/devices/{id}/file          -- только владелец и active/applied ключ
GET    /api/v1/me/subscriptions              -- свои тариф, срок и лимиты
GET    /sub/{token}                          -- bearer subscription; только active/applied ключи
```

Read-only admin API:

```text
GET    /api/v1/admin/clients
GET    /api/v1/admin/clients/{id}            -- metadata/status, без материалов подключения
GET    /api/v1/admin/overview                -- агрегированные состояния
```

Все пользовательские repository queries для key detail/revoke ограничиваются одновременно `id` и `user_id` из JWT. Никакой `user_id`, `node_id`, UUID или limit из request body не даёт права на чужой ресурс или другую ноду. Admin audience не превращается в разрешение получить пользовательские subscription tokens или конфиги.

Все операции, меняющие VPN-доступ, проходят через единый provisioning service: проверка владения/entitlement → транзакция БД → revision → sync → acknowledgement → наблюдаемый per-key статус. Handler не должен вручную дублировать эту цепочку.

### 9.4. Осознанное ограничение первой версии

Сейчас backend генерирует один фиксированный VLESS+TCP+REALITY inbound на ноду. Поэтому первая версия повторяет **клиентскую модель и удобство выдачи 3x-ui**, но не универсальный редактор протоколов и транспортов.

```text
Одна нода = один управляемый VLESS+REALITY inbound.
Один пользователь = один активный ключ сейчас; max_keys тарифа позже может разрешить несколько.
Администратор = read-only наблюдатель клиентов.
```

Произвольные inbound, VMess/Trojan/Shadowsocks, IP/HWID limits, боты и другие расширенные функции не входят в первый этап. Multi-key UI включается только вместе с тарифным лимитом больше одного; до этого модель данных не должна мешать такому расширению.

---

## 10. Критичные проблемы текущего кода

Эти проблемы важнее визуальной переработки админки.

| Приоритет | Проблема | Последствие |
|---|---|---|
| Critical | Telegram принимает отдельный client-supplied email и может связать identity с чужим аккаунтом | Риск захвата аккаунта, включая admin |
| High | `CreateForMe` сейчас безусловно возвращает 403, а admin `CreateForUser` создаёт device без проверки активной подписки | Целевой self-service ещё не реализован; существующий admin-путь противоречит read-only модели и entitlement |
| Critical | Блокировка пользователя и истечение подписки не удаляют UUID из XRay | VPN продолжает работать после запрета |
| Critical | В Compose заданы известные DB/JWT secrets | Компрометация при использовании как есть |
| High | Step 2 и Step 3 проверены локально, но на реальные VPS не развёртывались | Production rollout требует отдельных inventory, backup и контролируемого обновления; локальный результат не заменяет эту проверку |
| High | `FindByCountry` игнорирует `countryCode` | Клиент FI/DE может попасть на произвольную online-ноду |
| High | `devices.updated_at` используется, но не создан миграцией | Ошибка привязки device к subscription |
| High | Создание subscription/device/link выполняется без единой транзакции | Частично созданные и несогласованные данные |
| High | Миграция `005` содержит `DROP TABLE subscriptions` | Потеря production-данных при неправильном применении |
| High | Панель не проверяет, что UUID в stats действительно принадлежит reporting-ноде | Подделка и повреждение статистики |
| Medium | Внешний REALITY client/TLS/HTTPS fallback не проверялся; прежняя plaintext HTTP-проба вернула 400 | Маскировка и внешний fallback не доказаны; проверка отнесена к Step 7 |
| Medium | Нулевой UUID добавляется как реальный клиент при пустом списке | Нежелательный известный идентификатор в конфигурации |
| Medium | Frontend получает `NEXT_PUBLIC_API_URL=http://panel-api:8080` | Браузер пытается обратиться к внутреннему Docker hostname |

### Resolved-local: прежние риски ноды, закрытые в Step 3

Эти записи сохраняют исторический контекст, но не описывают текущий Compose и не означают production rollout:

- **Отсутствие initial config push после `hello`:** панель уже отправляет initial snapshot и повторяет синхронизацию после reconnect; E2E подтвердил initial `applied` без дублирующего same-hash restart.
- **Docker socket и root-контроль Docker-хоста:** socket и Docker CLI отсутствуют, agent управляет только дочерним XRay; контейнер работает nonroot с `NET_BIND_SERVICE`.
- **Отсутствие revision/ack и скрытые ошибки применения:** реализованы revision/hash, `applied`/`failed`, guards для stale/conflicting revisions и проверка candidate до смены active; ошибки больше не подтверждаются как успех.
- **Прежний default decoy без реального сайта:** добавлены статический сайт и nginx-конфигурация, внутренняя связность проверена. Это не закрывает отдельный активный риск внешнего REALITY/fallback.
- **Непредсказуемая версия XRay и host networking ноды:** XRay закреплён на 26.11.9, сервисы находятся во внутренней сети, наружу опубликован только `443/tcp`.

Дополнительный эксплуатационный риск: текущий agent снимает XRay stats с `-reset=true`. Если панель недоступна после сброса локальных counters, неподтверждённые данные могут быть потеряны. При проектировании sync нужно добавить повторную доставку или явно принять возможную потерю статистики.

---

## 11. Decoy и REALITY

На каждой ноде `decoy-site` собирается как версионируемый образ:

- собственный статический сайт в `decoy-site/`;
- собственный `nginx.conf`;
- запрет directory listing и лишних методов;
- нормальные HTML/CSS/JS, favicon, robots.txt и реалистичные HTTP-заголовки;
- доступ только из внутренней Docker-сети;
- никаких ссылок на панель или VPN в контенте и логах ответов.

**Важно:** внешний REALITY `dest/target` и локальный decoy fallback — не одно и то же. Нужно отдельным интеграционным тестом проверить, что именно видит обычный браузер/сканер при обращении к ноде на `:443`, и что fallback до `decoy-site:80` действительно работает с выбранной версией XRay. Наличие nginx-контейнера само по себе не доказывает корректную маскировку.

---

## 12. Безопасность и эксплуатация

### Обязательный минимум

- Все секреты только через `.env`/Docker secrets; существующие dev secrets заменить.
- NPM admin `:81` не публиковать в интернет: localhost + SSH tunnel или allowlist/VPN.
- PostgreSQL и StatsService не публиковать наружу.
- Разные DB roles и DSN для двух баз.
- Разные JWT audience/type/secret для admin и customer.
- Серверная проверка admin/user status, refresh session rotation и revocation.
- Rate limit login, body-size limits и HTTP server timeouts.
- Enroll token одноразовый; после регистрации нода получает отдельный rotatable credential.
- REALITY private keys и служебные UUID никогда не попадают в браузер пользователя или логи.
- Email, password hashes, OAuth identity и веб-сессии не передаются на VPN-ноды; agent payload содержит только технические UUID и параметры ноды.
- Все key detail/config/QR/file/revoke операции ограничиваются владельцем на уровне SQL и проверяются тестами cross-user access.
- Admin clients API только read-only и не возвращает VLESS URI, QR, config, subscription tokens или управляющие credentials.
- Pending/failed ключи не выдаются как рабочие; config/subscription включают только UUID из подтверждённой applied revision.
- Subscription responses используют `Cache-Control: no-store`, bearer token ротируется при revoke/rotate, публичный endpoint имеет rate limit.
- Создание ключей сериализуется по пользователю; параллельные запросы и retries не превышают effective `max_keys`.
- Проверка `device.node_id == reporting node_id` и неотрицательных stats.
- Закреплённые версии Docker images и XRay.
- Бэкап обеих БД, автоматическая проверка восстановления и копия вне основного VPS.

### Границы компрометации

- Компрометация VPN-ноды не должна давать доступ к PostgreSQL и админским сессиям.
- При этом на ноде неизбежно находятся её REALITY private key, активные UUID и, для entry, служебный UUID маршрута. Их компрометацию нужно уметь ликвидировать через rotate/revoke.
- Две базы в одном PostgreSQL разделяют данные и права приложения, но не защищают от компрометации самого PostgreSQL-хоста. Если позже потребуется физическая изоляция, `vpn_admin` выносится отдельно без изменения доменной модели.

---

## 13. Готовность к Kubernetes

Kubernetes не нужен для первого рабочего релиза, но решения выше сохраняют путь переноса:

- VPN-нода = Pod с контейнерами `vpn-node` и `decoy-site`;
- никакого Docker socket и управления Docker изнутри Pod;
- публичный `443/tcp` через LoadBalancer или явно обоснованный `hostNetwork`, а не одновременно с конфликтующим NodePort;
- PostgreSQL = StatefulSet с PVC или внешний managed PostgreSQL;
- секреты = Kubernetes Secrets/External Secrets;
- конфигурация ноды всё равно приходит через outbound WSS;
- первоначально контейнер `panel` остаётся одной репликой из-за in-memory WebSocket hub в его Go API.

Масштабирование API до нескольких реплик потребует общего connection/state layer или маршрутизации agent-соединений. Это отдельная задача; добавлять Redis/NATS заранее не нужно.

---

## 14. Пошаговый план реализации

Каждый шаг должен заканчиваться проверяемым результатом. Не переходим к следующему, пока предыдущий не прошёл тесты.

### Шаг 0. Зафиксировать production-базовую линию

> **Локальный статус (OrbStack):** проверка control stack (`admin-ui`, `user-ui`, API, PostgreSQL, Redis, NPM, `backup`) пройдена. Интеграционный тест миграций пройден: чистая установка, сохранение legacy-данных и идемпотентность до версии 8. Дамп фактически запущенного стека восстановлен в изолированную БД с совпадающим числом строк в `users`, `offerings` и `auth_sessions`. Инвентарь реальной VPS пока не выполнен.

- Снять инвентарь текущей VPS: версии образов, XRay config без публикации секретов, домены, порты, volumes, схема БД и список UUID.
- Сделать и проверить резервную копию production БД и конфигураций.
- Зафиксировать, какие UUID/REALITY keys нужно сохранить, чтобы не перевыпускать клиентские конфиги.
- Добавить/запустить базовые Go tests, frontend build и Compose config validation.

**Готово, когда:** есть восстановимый backup и понятная карта отличий реальной VPS от репозитория. Production пока не меняется.

### Шаг 1. Исправить безопасность и корректность текущего контура

- Убрать Telegram auto-link по непроверенному email; исправить проверку Telegram auth и freshness.
- Запретить user self-provisioning без активной подписки.
- Разделить access/refresh JWT, реализовать refresh/revoke и проверку статуса.
- Добавить недостающие поля/роуты, транзакцию provisioning.
- Исправить выбор страны.
- Централизовать проверку enabled/user/subscription/expiry/traffic при генерации XRay clients.
- Убрать hardcoded secrets, закрыть NPM admin и не использовать dev payment stub в production.
- Добавить scheduler пересчёта истёкших подписок/клиентов.

**Готово, когда:** тесты доказывают, что blocked/expired/over-limit клиент исчезает из сгенерированного XRay config, а создание клиента без права невозможно.

### Шаг 2. Разделить PostgreSQL на `vpn_admin` и `vpn_service`

- Использовать service `DATABASE_URL` и отдельный `ADMIN_DATABASE_URL`, два pool, независимые migration sets и разные DB/JWT credentials.
- Вынести admin identity/session/audit из общей `users`; обе БД имеют собственную `auth_sessions`, а общий `auth.SessionRepository` получает соответствующий pool.
- Перенести существующих `role=admin` в `admins`, customers оставить в `vpn_service`; порядок `MigratePanel` и destructive 009 описаны в разделе 5.4.
- Убрать cross-database FK, в том числе не связывать `admin_audit_log.target_id` с service-таблицами.
- Обновить health checks, backup/restore и права DB users.
- Поддерживать реализованный wiring `config` → `MigratePanel` → repositories/token services → admin/customer HTTP routes и middleware; Admin UI использует `/api/v1/auth/admin/{login,refresh,logout}` и `/api/v1/admin/me`.
- На существующем PostgreSQL volume вручную выполнить документированный init script до запуска обновлённой панели, пока `POSTGRES_USER`/`POSTGRES_DB` ещё идентифицируют legacy role/БД; initdb автоматически работает только на fresh volume. До destructive 009 устранить OAuth-only admins через controlled password recovery и явно переназначить/удалить admin-owned devices/subscriptions без silent deletion.

**Локальный статус: критерий Step 2 выполнен.** Проверки дали следующие результаты:

- На loopback PostgreSQL прошли fresh/legacy `MigratePanel`, повторная миграция и идемпотентность, OAuth-only/admin-resource blocking, same-physical-DB detection и DSN со scheme `postgresql`.
- `go test -race ./...` и `go vet ./...` прошли.
- Существующий `vpn-step0` обновлён in place с сохранением volumes; service schema 9, admin schema 1. Admin UUID и customer UUID сохранены, стек остаётся запущенным.
- Admin/customer passwords принимаются только соответствующим auth flow; cross-audience access отклоняется. Refresh rotation и logout прошли.
- Playwright admin login и same-origin API requests прошли с нулём console errors.
- Оба backup восстановлены в отдельные пустые БД; row counts и версии схем совпали с источниками.

Admin auth работает только с `vpn_admin`, customer/provisioning — с `vpn_service`, обе БД восстанавливаются из backup, существующие UUID сохранены. Реальные VPS не изменялись и требуют отдельного production rollout после inventory/backup.

### Шаг 3. Сделать надёжную двухконтейнерную ноду

- Собрать новый `vpn-node` image с agent + pinned XRay.
- Реализовать agent как supervisor дочернего XRay; убрать Docker socket.
- Перевести Compose на внутреннюю сеть и единственный опубликованный `443/tcp`.
- Добавить revision/hash, первый push после hello, ack, atomic write, config test и last-known-good.
- Собрать минимальный реальный `decoy-site`.
- Настроить stdout/local logs и ротацию без отдельного обязательного log-server.

**Локальный статус: критерий Step 3 выполнен.** Новая пустая нода проверена в изолированном окружении; production и реальные VPS не изменялись, `vpn-step0` в рамках этого шага не трогали. Это не production rollout. **Step 4 не начат.**

Факты реализации:

- Compose ноды содержит ровно два сервиса: `vpn-node` (Go agent + pinned XRay **26.11.9**) и `decoy-site`. Наружу опубликован только `443/tcp`; `vpn-node` работает nonroot с `NET_BIND_SERVICE`, Docker socket и Docker CLI отсутствуют.
- Agent сам запускает, наблюдает и контролируемо перезапускает дочерний XRay без Docker API. Существующий initial push после `hello` в `backend/internal/agentstream/handler.go` сохранён, второй независимый push не добавлен.
- Реализованы config revision/hash и различимые `applied`/`failed` ack, стабильный hash пустой ноды, per-node push ordering, reconnect при переполнении очереди и guards против stale/conflicting revisions.
- Candidate `.json` записывается атомарно, проходит `xray run -test` и проверку реального запуска до смены active. State сохраняется атомарно; last-known-good не заменяется неподтверждёнными данными и используется для rollback.
- Agent и XRay пишут эксплуатационные логи в stdout/stderr; настроен Docker `local` logging driver с ротацией `100m` × `10`. Отдельный обязательный `log-server` отсутствует.

Проверки:

- `go test -race ./...` и `go vet ./...` прошли полностью.
- Полный `TEST_DATABASE_URL=<isolated-loopback-DSN> go test -race -v ./internal/storage` прошёл без `SKIP` и `FAIL`, включая fresh/legacy schema **10** после миграции 010 и node sync SQL.
- Изолированный E2E с временной fake panel и реальными двумя контейнерами подтвердил initial `applied` после `hello`, reconnect/restart без duplicate same-hash restart, идемпотентность и `applied` при последующем valid recovery. Также проверены внутренний decoy, listeners на `443` и `127.0.0.1:10085`, stdout/stderr logging и настройки rotation.
- Negative E2E подтвердил `failed` при hash mismatch и XRay-invalid config с неизменными active/state/PID. При failed real-start прежний active/state и old last-known-good не были заменены, прежняя рабочая конфигурация восстановлена; последующий valid candidate успешно получил `applied`.
- Временный test harness и все созданные для проверки собственные Docker resources удалены.

**Ограничение проверки:** внешний REALITY client/TLS/HTTPS fallback probe не выполнялся и остаётся задачей Step 7. Прежняя plaintext HTTP fallback-проба вернула 400 и не считается успешной проверкой fallback. Внутренняя связность с decoy не заменяет внешнюю проверку маскировки.

**Готово, когда:** новая пустая нода поднимается двумя контейнерами, автоматически получает config, переживает reconnect/restart, не принимает повреждённый config и не требует Docker socket. **Локально этот критерий выполнен перечисленными проверками; для production требуется отдельный rollout после inventory/backup.**

### Шаг 4. Построить self-service кабинет ключей и read-only админку

- Вынести create/revoke/reissue и автоматическое истечение VPN-доступа в единый provisioning service с транзакцией, revision, sync и acknowledgement.
- Реализовать `POST /api/v1/me/devices` как идемпотентный get-or-create: active user, активная подписка, серверный effective `max_keys = 1`, сериализация параллельных созданий по пользователю и запрет клиентского `node_id`.
- Хранить в модели `max_keys` с текущим значением 1, не закладывая постоянный запрет на несколько `devices`: позже лимит станет тарифным. Активация подписки даёт entitlement, но не создаёт ключ автоматически.
- Расширить `devices` наблюдаемым per-key provisioning status и связью с applied revision; pending/failed ключ не считается рабочим и не попадает в config/QR/subscription выдачу.
- Сделать `/app`: регистрацию/вход по email/password, Google и Telegram, создание собственного ключа, VLESS URI, QR, config download, subscription link, локацию, активность, трафик/лимит, тариф и окончание оплаченного срока.
- Ограничить все key detail/config/QR/file/revoke операции владельцем на уровне SQL; исправить авторизованную выдачу QR/file и ротацию subscription token при отзыве/перевыпуске.
- Сделать `/admin` read-only: список всех пользователей/ключей, владелец, локация, статусы, сроки, трафик, активность, desired/applied revision и ошибки sync. Не добавлять admin create/edit/enable/disable/revoke/reset/rotate, выдачу чужих QR/config или ручную активацию доступа; существующий admin create-device путь вывести из целевого API.
- Объединить admin/user frontend в `panel-web`, а Next.js и Go API — в один nonroot контейнер `panel` с supervisor и healthcheck обоих процессов. На control VPS сохранить отдельные `postgres` (две базы), `log-server`, `backup` и NPM; убрать неиспользуемую Redis-зависимость до удаления сервиса.
- Покрыть параллельные создания и retries, cross-user доступ, offline/failed/reconnect, отсутствие секретов в API/log payload и подтверждённый отзыв. Сохранить существующий initial push после `hello`, без второго независимого контура.

**Готово, когда:** пользователь с активной подпиской сам создаёт ключ в `/app`; повторные и параллельные запросы не создают второй; только после `applied` он получает QR/VLESS URI, подключается реальным клиентом к изолированной ноде и видит свои трафик, активность, тариф и срок. Пользователь не может получить чужие данные; админ видит всех клиентов и состояния, но не имеет API/UI для их изменения или получения материалов подключения. Отзыв/перевыпуск владельцем подтверждённо удаляет старый UUID после sync. Проверки локальные, production не изменяется.

### Шаг 5. Запустить первую прямую FI-ноду

- Добавить корректные `country_code`, region, capacity, enabled/drain и серверный выбор ноды внутри локации без fallback в другую страну.
- Зарегистрировать ровно одну заранее подготовленную FI VPS в инвентаре панели; секреты и agent credentials не показывать пользователю.
- Развернуть на ней проверенные Step 3 `vpn-node` + `decoy-site`, outbound WSS и last-known-good; пользовательские identity и пароли на ноду не передавать.
- Провести полный путь: вход пользователя → активная подписка → self-service создание → `applied` → QR/VLESS → реальное подключение → трафик/срок в кабинете → read-only наблюдение админом.
- Проверить FI egress IP и отсутствие VPN-трафика на control VPS; disabled/draining нода не получает новых ключей, существующие не переназначаются молча.
- До реализации реальных платежей использовать только перенесённые или тестовые активные подписки. Dev payment stub запрещён в production; этот шаг является техническим rollout, а не доказательством коммерческого запуска.

**Готово, когда:** пользователь создаёт ключ через веб и получает FI egress IP; ключ активируется только после `applied`; выключенная/draining нода не получает новых клиентов; control VPS не пропускает VPN-трафик; в пользовательском UI доступна только FI, а добавление следующей локации не требует менять provisioning-контракт.

### Шаг 6. Масштабировать локации и заменяемые ноды

- Добавлять новые VPS и страны через инвентарь нод и тот же enroll/WSS/provisioning протокол, без изменения self-service API.
- Показывать пользователю только включённые и доступные локации; конкретную ноду выбирает сервер с учётом online/capacity/drain.
- Поддержать несколько нод в одной локации и контролируемое распределение новых ключей.
- Реализовать замену ноды: enroll новой → проверка config/decoy → drain старой → только явное переназначение существующих ключей → проверка обновлённой выдачи → вывод старой после наблюдения.
- Сохранять UUID при переназначении, где это возможно; endpoint меняется через обновлённую подписку только после подтверждения новой ноды. Не выполнять скрытую миграцию клиентов при отказе.
- Проверить rollback и независимость локаций: отказ одной страны не перенаправляет пользователя в другую без явного решения.

**Готово, когда:** вторая тестовая нода или локация добавляется конфигурацией, получает новые self-service ключи и показывает собственный egress; draining исключает новые назначения; замена ноды и rollback проверены без потери существующего доступа; пользователь по-прежнему видит только доступные локации и собственные ключи. Каскад RU → FI остаётся отдельным опциональным расширением после этого шага, а не его обязательной частью.

### Шаг 7. Довести decoy и защиту нод

- Наполнить сайты, вынести разные варианты контента в версионируемые образы.
- Проверить REALITY target и fallback внешними HTTPS-пробами; plaintext HTTP `400` успешной проверкой не считается.
- Настроить firewall, rate limits панели и `/sub/`, credential rotation и безопасное обновление образов.
- Проверить отсутствие лишних открытых портов, утечек identity/secrets в API и логах, а также продолжение работы VPN-клиентов после hardening.

**Готово, когда:** проверки обычным браузером и TLS-сканером дают ожидаемый результат, VPN-клиенты продолжают работать, управляющие порты из интернета закрыты, а компрометация ноды не раскрывает пользовательские identity, PostgreSQL или admin sessions.

### Шаг 8. Перенести действующую установку без потери клиентов

- Развернуть новый control VPS рядом со старой системой с единым `panel`, двумя БД, `log-server` и backup.
- Перенести БД двумя наборами миграций, сохранить существующие UUID и связь каждого ключа с его владельцем; не создавать replacement-ключи административным путём.
- Зарегистрировать существующую VPS как отдельную ноду либо постепенно заменить её FI-нодой по процедуре Step 6.
- Перевести небольшую тестовую группу, затем остальных; пользовательские кабинеты должны показывать только их собственные перенесённые ключи, сроки и трафик.
- Настроить новый домен/WSS и только после проверки отключить старую all-in-one панель.
- Сохранить rollback до завершения наблюдения.

**Готово, когда:** все активные клиенты управляются новой панелью, старые UUID работают или контролируемо перевыпущены владельцем, control VPS не пропускает VPN-трафик, ownership сохранён и rollback проверен.

### Шаг 9. Добавить реальные платежи, тарифные лимиты и Kubernetes

- После стабилизации provisioning подключить реальный платёжный цикл с webhook verification, идемпотентной активацией и продлением. Активация даёт право создать ключ, но не создаёт его вместо пользователя; dev stub запрещён в production.
- Включить tariff-driven `max_keys` и multi-key UI только при лимите больше одного; сохранить текущий лимит 1 до явной смены тарифной политики. Проверить expiry/quota/reset и отзыв лишних слотов при смене тарифа без silent deletion.
- После стабильного Compose подготовить production-grade Kubernetes manifests для единого `panel`, PostgreSQL и нод; текущие minikube-файлы считать только черновиком. Секреты, PVC/managed PostgreSQL, outbound WSS и одна начальная реплика panel из-за in-memory hub сохраняются.

Отдельный формальный блок «Готово, когда» для Step 9 по-прежнему не задаётся. До выполнения платёжного пункта допустимы технический pilot и перенесённые подписки, но не коммерческий запуск через stub. Если продажи нужны раньше Step 9, платёжный подэтап должен быть явно перенесён вперёд после стабилизации Step 4, а не заменён обходом entitlement.

---

## 15. Предлагаемый первый рабочий пакет

Первый практический спринт должен объединять только **шаги 0–1** и подготовку миграций шага 2:

1. Production inventory + backup/restore check.
2. Security/auth/provisioning fixes.
3. Тесты на revoke/block/expiry/country selection.
4. Forward-only миграции без удаления существующих таблиц.

После этого можно безопасно разделять БД и строить новый UI. Начинать с копирования внешнего вида 3x-ui до этих исправлений означало бы построить новую панель поверх неработающих правил доступа.

---

## 16. Итоговые архитектурные решения

- **Один VPS управления, один контейнер `panel` с frontend+backend, один домен; отдельные `log-server` и backup.**
- **Один PostgreSQL instance, две базы и два набора credentials.**
- **VPN-нода = `vpn-node` + `decoy-site`, без Docker socket и отдельного log-server.**
- **Ноды не обращаются к БД, не получают пользовательские identity и работают по последней подтверждённой конфигурации.**
- **`devices` — self-service модель VPN-ключа: владелец создаёт/перевыпускает свой ключ, сейчас один активный, позже лимит задаёт тариф.**
- **Администратор только просматривает всех клиентов и состояния; клиентские ключи и материалы подключения не изменяет и не получает.**
- **Первая и пока единственная локация — одна FI VPS; дополнительные ноды и локации используют тот же provisioning/sync контур.**
- **Прямые ноды обязательны для первой версии; каскад RU → FI — отдельное опциональное расширение.**
- **Сначала надёжность и self-service клиентский контур, затем FI rollout, масштабирование локаций, production-миграция, платежи/тарифные лимиты и Kubernetes.**
