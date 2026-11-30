# Целевая архитектура VPN-сервиса

> Статус: предложение для поэтапной реализации. Документ составлен по исходному коду репозитория; состояние действующих VPS и production-конфигурации не проверялось.
>
> Актуализация Step 2: **локальные критерии завершены**. Loopback PostgreSQL integration, блокировки edge cases, `go test -race ./...` и `go vet ./...` прошли. Локальный `vpn-step0` обновлён in place с сохранением volumes; схемы service 9/admin 1, раздельная auth, UI login, refresh/logout и восстановление обоих backups проверены. Стек остаётся запущенным. Реальные VPS не изменялись; подробности приведены в разделе 14.
>
> Актуализация Step 3: **локальный критерий завершён**. Двухконтейнерная нода без Docker socket, протокол revision/hash с applied/failed ack и last-known-good проверены полными Go/storage-тестами и изолированным E2E, включая отказ реального запуска candidate с сохранением прежней рабочей конфигурации. Production и реальные VPS не изменялись, `vpn-step0` в рамках Step 3 не трогали; Step 4 не начат. Внешние REALITY client/TLS/HTTPS fallback-пробы остаются задачей Step 7; подробности приведены в разделе 14.

## 1. Цель

Получить одну центральную точку управления и независимые VPN-ноды:

- один домен панели для администраторов и пользователей;
- один Go API, без разделения на микросервисы;
- один PostgreSQL-сервер с двумя логическими базами: `vpn_admin` и `vpn_service`;
- VPN-трафик не проходит через VPS с панелью;
- отдельные ноды в Финляндии, Германии и других странах;
- опциональный каскад `Россия → Финляндия` и последующие двухнодовые маршруты;
- на каждой VPN-ноде ровно два функциональных контейнера: `vpn-node` и `decoy-site`;
- административная модель и основные рабочие сценарии — как в 3x-ui;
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
| Панель | Отдельные admin/user frontend и один API | Один домен; постепенно один `panel-web` с `/admin` и `/app` |
| Базы | `vpn_admin`/`vpn_service`, отдельные pool/DSN/миграции и composition root; локальный Step 2 завершён, включая in-place upgrade `vpn-step0` и restore обеих БД | Контролируемый rollout того же контура на реальные VPS после inventory и backup; реальные VPS пока не изменены |
| Нода | Локально ровно два Compose-сервиса: `vpn-node` (agent + pinned XRay 26.11.9) и `decoy-site`; опубликован только `443/tcp`, логи в stdout с Docker rotation | Тот же контур на реальных VPS после отдельного контролируемого rollout; production пока не изменён |
| Управление XRay | Локально agent запускает и перезапускает XRay как дочерний процесс; Docker socket и Docker CLI отсутствуют | Агент управляет XRay как дочерним процессом внутри `vpn-node` без Docker API |
| Страны | `FindByCountry` игнорирует страну | Нода имеет страну/регион; выбор только среди включённых и online-нод нужной страны |
| Каскад | Только `freedom` direct outbound | Отдельная модель маршрута entry → exit и генерация двух согласованных конфигов |
| 3x-ui | Админка управляет аккаунтами, нодами и тарифами | Центральный экран «Клиенты» с UUID, лимитами, QR, enable/disable и статистикой |
| Decoy | Минимальный реальный статический сайт и nginx реализованы, внутренняя связность проверена локально; внешний fallback ещё не проверен | Версионируемый сайт и nginx-конфигурация на каждой ноде; внешние REALITY/fallback-пробы в Step 7 |

**Вывод:** это эволюция текущего кода, а не новый проект.

---

## 3. Целевая общая схема

```mermaid
flowchart LR
    Admin[Администратор] -->|HTTPS| Domain[panel.example.com]
    User[Пользователь] -->|HTTPS| Domain

    subgraph CP[VPS Control Plane — без VPN-трафика]
        NPM[Nginx Proxy Manager\n80/443]
        Web[panel-web\nNext.js: /admin и /app]
        API[panel-api\nGo modular monolith]
        PG[(PostgreSQL 16\nодин контейнер)]
        ADB[(vpn_admin)]
        SDB[(vpn_service)]
        Backup[backup\npg_dump обеих БД]

        Domain --> NPM
        NPM --> Web
        NPM --> API
        API --> ADB
        API --> SDB
        ADB --- PG
        SDB --- PG
        Backup --> PG
    end

    subgraph RU[VPS Россия — entry]
        RUNode[vpn-node\nnode-agent + XRay]
        RUSite[decoy-site\nnginx]
        RUNode --- RUSite
    end

    subgraph FI[VPS Финляндия — direct/exit]
        FINode[vpn-node\nnode-agent + XRay]
        FISite[decoy-site\nnginx]
        FINode --- FISite
    end

    subgraph DE[VPS Германия — direct]
        DENode[vpn-node\nnode-agent + XRay]
        DESite[decoy-site\nnginx]
        DENode --- DESite
    end

    RUNode -. Исходящий WSS .-> NPM
    FINode -. Исходящий WSS .-> NPM
    DENode -. Исходящий WSS .-> NPM

    ClientRU[Клиент РФ] == VLESS + REALITY ==> RUNode
    ClientFI[Прямой клиент FI] == VLESS + REALITY ==> FINode
    ClientDE[Клиент DE] == VLESS + REALITY ==> DENode
    RUNode == Служебный VLESS + REALITY ==> FINode
    RUNode --> InternetRU[Интернет / RU direct при split-режиме]
    FINode --> Internet[Интернет]
    DENode --> Internet
```

### Основные правила

1. **Control plane не является VPN-нодой.** На нём нет XRay и пользовательского VPN-трафика.
2. **Только панель работает с PostgreSQL.** Ноды не получают строки подключения к БД.
3. **Ноды сами подключаются к панели по WSS.** Панель не подключается к SSH или Docker API нод.
4. **Пользовательский VPN login и вход в панель — разные вещи.** Веб-аутентификация происходит в панели; VPN-аутентификация — по UUID в VLESS на ноде.
5. **Нода не запрашивает панель при каждом VPN-подключении.** Она получает полный список разрешённых UUID заранее и проверяет его локально в XRay.
6. **Финляндия может одновременно быть самостоятельной нодой и exit-нодой каскада.** Роль не должна жёстко ограничивать ноду навсегда.

---

## 4. Control Plane

### 4.1. Контейнеры на центральном VPS

| Контейнер | Назначение | Публичный доступ |
|---|---|---|
| `npm` | TLS, единый домен, reverse proxy, WebSocket | `80/tcp`, `443/tcp` |
| `panel-web` | Admin UI, затем User UI в одном Next.js приложении | Только через NPM |
| `panel-api` | Auth, клиенты, ноды, маршруты, подписки, статистика | Только через NPM |
| `postgres` | Две базы в одном PostgreSQL 16 | Нет; только внутренняя Docker-сеть |
| `backup` | Резервное копирование обеих БД | Нет |

Redis на первом этапе убираем: сейчас он обязателен при запуске, но фактически не используется. Отдельный `log-server` в минимальной схеме тоже не нужен: stdout контейнеров + Docker `local` logging driver с ограничением размера и ротацией. Централизованные логи можно добавить позже как необязательную инфраструктуру.

### 4.2. Единая точка входа

```text
https://panel.example.com/admin        — административная панель
https://panel.example.com/admin/login  — вход администратора
https://panel.example.com/app          — пользовательский кабинет (следующий этап)
https://panel.example.com/login        — вход пользователя
https://panel.example.com/api/v1/...   — API
https://panel.example.com/sub/{token}  — публичная VPN-подписка
wss://panel.example.com/api/v1/nodes/stream — подключение node-agent
```

Один домен не означает одинаковые права. Для admin и user используются разные auth endpoints, разные JWT audience/type и разные серверные middleware. Администратор не должен входить через непроверенную привязку Telegram/Google к email.

### 4.3. Почему модульный монолит

Один `panel-api` сохраняет простые транзакции внутри сервисной БД, простой Compose и простую отладку. Разделение делается на уровне Go-пакетов и двух БД, а не через сетевые микросервисы. Масштабировать панель горизонтально на первом этапе не требуется.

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

devices                  -- в UI называется «VPN-клиенты»
  id, user_id, subscription_id, node_id, route_id,
  name, uuid, protocol,
  enabled, expires_at, traffic_limit_bytes,
  total_traffic_bytes, last_activity_at,
  created_at, updated_at, revoked_at

offerings
  id, name, country_code, region, route_id,
  duration_months, price_rubles, traffic_limit_bytes,
  is_active, is_available, created_at, updated_at

subscriptions
  id, user_id, offering_id, subscription_token,
  status, started_at, expires_at, total_traffic_bytes,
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

### 8.1. Прямая нода: Финляндия или Германия

```text
1. Админ создаёт пользователя и VPN-клиента.
2. Панель выбирает включённую online-ноду нужной страны с учётом capacity.
3. Панель создаёт UUID и сохраняет device + новую config revision.
4. Нода получает snapshot и подтверждает применение.
5. Панель показывает VLESS URI, QR и subscription link.
6. Клиент подключается к публичному IP ноды:443.
7. XRay проверяет REALITY и UUID локально.
8. Нода отправляет трафик напрямую через freedom outbound.
```

Пользователь видит страну, но не видит внутренние токены, приватные REALITY-ключи и управляющие параметры ноды.

### 8.2. Каскад: Россия → Финляндия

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

## 9. Админка по модели 3x-ui

Ориентир — официальная модель [MHSanaei/3x-ui](https://github.com/MHSanaei/3x-ui): inbounds/nodes, per-client UUID, enable/disable, expiry, traffic quota/reset, online/activity, QR/share/subscription и статистика.

Мы воспроизводим рабочую модель и UX в существующем Next.js, а не переносим 3x-ui целиком. Если позже потребуется копирование исходного кода 3x-ui, необходимо отдельно учесть его GPL-3.0 license.

### 9.1. Разделы первой административной версии

1. **Dashboard**
   - online/offline ноды;
   - число пользователей и активных VPN-клиентов;
   - суммарный трафик;
   - ошибки применения конфигурации;
   - истекающие клиенты/подписки.

2. **Ноды**
   - страна, регион, адрес, enabled, online/offline;
   - desired/applied revision и последняя ошибка;
   - enroll token показывается один раз;
   - REALITY public key, SNI/dest и decoy settings;
   - нагрузка: количество клиентов и трафик;
   - действия: sync, disable/drain, rotate credential.

3. **VPN-клиенты — центральный экран**
   - поиск по имени, email, UUID;
   - фильтры по ноде, стране, пользователю и статусу;
   - UUID, remark/name, владелец, нода/маршрут;
   - enabled/disabled;
   - expiry и оставшееся время;
   - лимит, uplink/downlink, total и остаток;
   - last activity; точный online — отдельная следующая возможность;
   - создание с генерацией или ручным вводом UUID;
   - редактирование, enable/disable, revoke;
   - сброс трафика и продление;
   - rotate UUID;
   - показать/скопировать VLESS URI;
   - QR-код и скачивание конфигурации;
   - ссылка на подписку.

4. **Пользователи**
   - только customer accounts из `vpn_service`;
   - статус, подписки и связанные VPN-клиенты;
   - блокировка пользователя отключает все его UUID после sync.

5. **Маршруты**
   - direct или entry → exit;
   - RU → FI как первый маршрут;
   - enabled, full/split_ru;
   - число клиентов и состояние синхронизации обеих нод.

6. **Подписки и тарифы**
   - текущие функции сохраняются;
   - добавляются лимиты, продление и корректная автоматическая экспирация.

7. **Администраторы и audit**
   - администраторы из `vpn_admin`;
   - история изменений клиентов, нод и маршрутов.

### 9.2. Осознанное ограничение первой версии

Сейчас backend генерирует один фиксированный VLESS+TCP+REALITY inbound на ноду. Поэтому первая версия повторяет **клиентскую модель 3x-ui**, но не универсальный редактор всех протоколов и транспортов.

```text
Одна нода = один управляемый VLESS+REALITY inbound.
Клиенты 3x-ui = текущие devices, расширенные лимитами и действиями.
```

Произвольные inbound, VMess/Trojan/Shadowsocks, IP/HWID limits, боты и другие расширенные функции не входят в первый этап. Добавлять их до стабильной синхронизации и каскада не следует.

### 9.3. Минимальный новый admin API

```text
GET    /api/v1/admin/clients
POST   /api/v1/admin/clients
GET    /api/v1/admin/clients/{id}
PATCH  /api/v1/admin/clients/{id}
POST   /api/v1/admin/clients/{id}/enable
POST   /api/v1/admin/clients/{id}/disable
POST   /api/v1/admin/clients/{id}/reset-traffic
POST   /api/v1/admin/clients/{id}/rotate-uuid
DELETE /api/v1/admin/clients/{id}
GET    /api/v1/admin/clients/{id}/config
GET    /api/v1/admin/clients/{id}/qr

GET/POST       /api/v1/admin/routes
GET/PATCH      /api/v1/admin/routes/{id}
POST           /api/v1/admin/routes/{id}/enable
POST           /api/v1/admin/routes/{id}/disable
POST           /api/v1/admin/nodes/{id}/sync
```

Все операции, меняющие VPN-доступ, проходят через единый provisioning service: изменение БД → revision → sync → acknowledgement. Handler не должен вручную дублировать эту цепочку.

---

## 10. Критичные проблемы текущего кода

Эти проблемы важнее визуальной переработки админки.

| Приоритет | Проблема | Последствие |
|---|---|---|
| Critical | Telegram принимает отдельный client-supplied email и может связать identity с чужим аккаунтом | Риск захвата аккаунта, включая admin |
| Critical | Любой авторизованный user может сам создать device с `node_id` без активной подписки | Обход тарифов и биллинга |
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
- первоначально `panel-api` остаётся одной репликой из-за in-memory WebSocket hub.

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

### Шаг 4. Построить админку клиентов по модели 3x-ui

- Расширить `devices` и ввести admin clients API.
- Вынести изменения VPN-доступа в единый provisioning service.
- Сделать Dashboard, Nodes и центральный экран Clients.
- Добавить create/edit/enable/disable/revoke, expiry/quota/reset, UUID rotation.
- Добавить VLESS URI, QR, config download и subscription link.
- Показывать desired/applied revision и ошибки sync в UI.
- Использовать `frontend/admin` как основу будущего единого `panel-web`.

**Готово, когда:** админ создаёт клиента в UI, получает рабочий QR, подключается реальным клиентом, видит трафик, а disable/revoke подтверждённо закрывает доступ.

### Шаг 5. Запустить прямые FI и DE

- Добавить корректные `country_code`, region, capacity, enabled/drain.
- Реализовать выбор ноды внутри выбранной страны.
- Развернуть независимо Финляндию и Германию.
- Проверить отсутствие VPN-трафика на control VPS.

**Готово, когда:** FI-клиент получает FI egress IP, DE-клиент — DE egress IP; выключенная/draining нода не получает новых клиентов; существующие клиенты корректно переназначаются только явной операцией.

### Шаг 6. Добавить каскад RU → FI

- Добавить `routes`, `route_id` у клиентов и служебный UUID маршрута.
- Расширить `xray.ConfigBuilder`: RU inbound + FI outbound, FI service client + direct outbound.
- Обновлять RU и FI как один маршрут с отдельными revision/ack для каждой ноды.
- Сначала реализовать `full`, затем `split_ru` с DNS/geo-тестами.
- Добавить UI маршрутов и отображение состояния обеих нод.
- Проверить failover/rollback при недоступной FI: не выдавать клиенту неподтверждённую рабочую конфигурацию.

**Готово, когда:** клиент подключается только к RU; в `full` внешний egress — FI; в `split_ru` проверенные RU-назначения выходят через RU, остальные через FI; отзыв клиента на RU закрывает доступ.

### Шаг 7. Довести decoy и защиту нод

- Наполнить сайты, вынести разные варианты контента в версионируемые образы.
- Проверить REALITY target и fallback внешними HTTPS-пробами.
- Настроить firewall, rate limits панели, credential rotation и безопасное обновление образов.
- Проверить отсутствие лишних открытых портов.

**Готово, когда:** проверки обычным браузером и TLS-сканером дают ожидаемый результат, VPN-клиенты продолжают работать, управляющие порты из интернета закрыты.

### Шаг 8. Перенести действующую установку без потери клиентов

- Развернуть новый control VPS рядом со старой системой.
- Перенести БД двумя наборами миграций и сохранить существующие UUID.
- Зарегистрировать существующую VPS как отдельную ноду либо постепенно заменить её FI-нодой.
- Перевести небольшую тестовую группу, затем остальных.
- Настроить новый домен/WSS и только после проверки отключить старую all-in-one панель.
- Сохранить rollback до завершения наблюдения.

**Готово, когда:** все активные клиенты управляются новой панелью, старые UUID работают или контролируемо перевыпущены, control VPS не пропускает VPN-трафик, rollback проверен.

### Шаг 9. Вернуться к пользовательскому кабинету и Kubernetes

- Перенести user screens в тот же `panel-web` под `/app`.
- Исправить авторизованную выдачу QR/file, multi-device и отображение лимитов.
- Добавить реальные платежи только после стабилизации provisioning.
- После стабильного Compose подготовить production-grade Kubernetes manifests; текущие minikube-файлы считать только черновиком.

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

- **Один VPS управления, один API, один домен.**
- **Один PostgreSQL instance, две базы и два набора credentials.**
- **VPN-нода = `vpn-node` + `decoy-site`, без Docker socket.**
- **Ноды не обращаются к БД и работают по последней подтверждённой конфигурации.**
- **`devices` развиваются в полноценную клиентскую модель 3x-ui.**
- **Прямые ноды и каскад используют один XRay builder и один provisioning/sync контур.**
- **RU → FI — опциональный route; FI одновременно остаётся самостоятельной нодой.**
- **Сначала надёжность и admin client management, затем страны, каскад, user UI и Kubernetes.**
