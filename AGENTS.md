# AGENTS.md

Этот файл задаёт рабочие правила для всего репозитория и фиксирует текущий порядок реализации целевой архитектуры. Источник архитектурного плана — `docs/TARGET_ARCHITECTURE.md`, раздел 14 (`docs/TARGET_ARCHITECTURE.md:628-745`). Этот файл не заменяет его: при изменении архитектурного плана оба документа нужно синхронизировать.

This file defines repository-wide working rules and records the current implementation order for the target architecture. The source of the architectural plan is `docs/TARGET_ARCHITECTURE.md`, section 14 (`docs/TARGET_ARCHITECTURE.md:628-745`). This file does not replace it: whenever the architectural plan changes, both documents must be kept in sync.

---

## RU — правила и план работы

### Язык и стиль

- Все ответы пользователю в этом проекте, включая пояснения, отчёты, вопросы и итоговые резюме, должны быть на русском языке.
- Repository artifacts — код, идентификаторы, обычные комментарии, сообщения логов, тесты, документация и commit/PR-тексты — следуют уже существующим conventions соответствующей части проекта. Двуязычность этого файла является явным исключением для него самого, а не требованием переводить остальные artifacts.
- Не менять язык существующего кода или комментариев без отдельной необходимости. Технические имена, пути, команды и идентификаторы оставлять в исходном виде.

### Обязательные рабочие правила

- Вносить минимальные изменения, достаточные для текущей задачи. Не делать попутных рефакторингов, переименований, реформатирования и изменений вне своей области.
- Перед изменением существующего кода изучить соседние реализации, зависимости, тесты и локальные инструкции. Использовать существующие паттерны проекта вместо новых абстракций без необходимости.
- Для каждого изменения запускать относящиеся к нему проверки: unit/integration tests, race/vet, frontend build, Compose validation или интеграционные проверки — в зависимости от затронутой области. Сообщать точные команды и результаты; невыполненную проверку не выдавать за пройденную.
- Каждый шаг плана завершается проверяемым результатом. Нельзя переходить к следующему шагу, пока предыдущий не прошёл тесты и не выполнены его критерии готовности.
- Не изменять production и реальные VPS без явного отдельного подтверждения пользователя на конкретное действие. Локальные проверки не являются разрешением на production rollout. Не публиковать секреты, UUID, REALITY private keys, токены, DSN и содержимое конфигураций с секретами.
- Не выполнять `git commit`, `git push`, `git reset`, `git rebase` и другие git mutations без явного отдельного запроса пользователя. Read-only команды вроде `git status` и `git diff` допустимы.
- Не трогать чужие незакоммиченные изменения и не расширять свою область работ без необходимости. Перед отчётом перечислять фактически изменённые файлы.
- `docs/TARGET_ARCHITECTURE.md` остаётся источником архитектурного плана. Если решение или последовательность шагов меняется, сначала/одновременно обновить источник и синхронизировать соответствующие разделы этого файла, не оставляя противоречивых инструкций.

### Текущее состояние и барьер перехода

- Step 0 имеет только частичный локальный результат: локальные проверки OrbStack выполнены, но инвентарь реальной VPS ещё не выполнен, поэтому production-базовая линия не зафиксирована полностью.
- **Step 2 локально выполнен:** заявленный в источнике критерий подтверждён перечисленными ниже проверками. Это не production rollout: реальные VPS не изменялись и требуют отдельного rollout после inventory/backup.
- **Step 3 локально реализован и проверен:** локальный критерий двухконтейнерной ноды подтверждён перечисленными ниже реализацией и проверками. Это не production rollout: production и реальные VPS не изменялись, `vpn-step0` не затрагивался.
- **Step 4 не начат.** Локальное завершение Step 3 не означает выполнения каких-либо задач Step 4.
- Первый push конфигурации после `hello` реализован панелью в `backend/internal/agentstream/handler.go`; этот поток сохранён и проверен на reconnect/restart, без второго независимого или дублирующего push.

### Общий принцип последовательности

Каждый шаг должен заканчиваться проверяемым результатом. Не переходим к следующему, пока предыдущий не прошёл тесты. Локальный статус не отменяет отдельные production-критерии, связанные с реальной VPS.

### Step 0. Зафиксировать production-базовую линию

**Локальный статус OrbStack:**

- Проверка control stack (`admin-ui`, `user-ui`, API, PostgreSQL, Redis, NPM, `backup`) пройдена.
- Интеграционный тест миграций пройден: чистая установка, сохранение legacy-данных и идемпотентность до версии 8.
- Дамп фактически запущенного стека восстановлен в изолированную БД с совпадающим числом строк в `users`, `offerings` и `auth_sessions`.
- Инвентарь реальной VPS пока не выполнен.

**Задачи:**

- Снять инвентарь текущей VPS: версии образов, XRay config без публикации секретов, домены, порты, volumes, схема БД и список UUID.
- Сделать и проверить резервную копию production БД и конфигураций.
- Зафиксировать, какие UUID/REALITY keys нужно сохранить, чтобы не перевыпускать клиентские конфиги.
- Добавить/запустить базовые Go tests, frontend build и Compose config validation.

**Готово, когда:** есть восстановимый backup и понятная карта отличий реальной VPS от репозитория. Production пока не меняется.

### Step 1. Исправить безопасность и корректность текущего контура

- Убрать Telegram auto-link по непроверенному email; исправить проверку Telegram auth и freshness.
- Запретить user self-provisioning без активной подписки.
- Разделить access/refresh JWT, реализовать refresh/revoke и проверку статуса.
- Добавить недостающие поля/роуты, транзакцию provisioning.
- Исправить выбор страны.
- Централизовать проверку enabled/user/subscription/expiry/traffic при генерации XRay clients.
- Убрать hardcoded secrets, закрыть NPM admin и не использовать dev payment stub в production.
- Добавить scheduler пересчёта истёкших подписок/клиентов.

**Готово, когда:** тесты доказывают, что blocked/expired/over-limit клиент исчезает из сгенерированного XRay config, а создание клиента без права невозможно.

### Step 2. Разделить PostgreSQL на `vpn_admin` и `vpn_service`

**Задачи:**

- Использовать service `DATABASE_URL` и отдельный `ADMIN_DATABASE_URL`, два pool, независимые migration sets и разные DB/JWT credentials.
- Вынести admin identity/session/audit из общей `users`; обе БД имеют собственную `auth_sessions`, а общий `auth.SessionRepository` получает соответствующий pool.
- Перенести существующих `role=admin` в `admins`, customers оставить в `vpn_service`; порядок `MigratePanel` и destructive 009 описаны в разделе 5.4 источника.
- Убрать cross-database FK, в том числе не связывать `admin_audit_log.target_id` с service-таблицами.
- Обновить health checks, backup/restore и права DB users.
- Поддерживать реализованный wiring `config` → `MigratePanel` → repositories/token services → admin/customer HTTP routes и middleware; Admin UI использует `/api/v1/auth/admin/{login,refresh,logout}` и `/api/v1/admin/me`.
- На существующем PostgreSQL volume вручную выполнить документированный init script до запуска обновлённой панели, пока `POSTGRES_USER`/`POSTGRES_DB` ещё идентифицируют legacy role/БД; initdb автоматически работает только на fresh volume. До destructive 009 устранить OAuth-only admins через controlled password recovery и явно переназначить/удалить admin-owned devices/subscriptions без silent deletion.

**Локальный статус: критерий Step 2 выполнен. Проверки дали следующие результаты:**

- На loopback PostgreSQL прошли fresh/legacy `MigratePanel`, повторная миграция и идемпотентность, OAuth-only/admin-resource blocking, same-physical-DB detection и DSN со scheme `postgresql`.
- `go test -race ./...` и `go vet ./...` прошли.
- Существующий `vpn-step0` обновлён in place с сохранением volumes; service schema 9, admin schema 1. Admin UUID и customer UUID сохранены, стек остаётся запущенным.
- Admin/customer passwords принимаются только соответствующим auth flow; cross-audience access отклоняется. Refresh rotation и logout прошли.
- Playwright admin login и same-origin API requests прошли с нулём console errors.
- Оба backup восстановлены в отдельные пустые БД; row counts и версии схем совпали с источниками.

**Подтверждённый локальный критерий:** admin auth работает только с `vpn_admin`, customer/provisioning — с `vpn_service`, обе БД восстанавливаются из backup, существующие UUID сохранены.

**Ограничение статуса:** реальные VPS не изменялись и требуют отдельного production rollout после inventory/backup. Не представлять локальную готовность как выполненную production-миграцию.

### Step 3. Сделать надёжную двухконтейнерную ноду — локально реализован и проверен

**Статус:** локальная реализация и проверки завершены, критерий Step 3 выполнен. Step 4 не начат. Это не production rollout: production и реальные VPS не изменялись, `vpn-step0` не затрагивался.

**Фактическая реализация:**

- Compose VPN-ноды содержит ровно два сервиса: `vpn-node` (Go agent + pinned XRay `26.11.9`) и `decoy-site`. Docker socket и Docker CLI отсутствуют, наружу опубликован только `443/tcp`; контейнер работает как nonroot с `NET_BIND_SERVICE`.
- Agent является supervisor дочернего XRay: сам запускает, наблюдает и перезапускает процесс без Docker API.
- Конфигурация имеет revision/hash и `applied`/`failed` ack. Реализованы стабильный hash пустой ноды, per-node push ordering, reconnect при переполненной очереди, а также guards против stale/conflicting revisions.
- Найден и исправлен bug с расширением candidate: candidate получает суффикс `.json` и проходит `xray run -test`. До смены active выполняется реальный запуск candidate; state записывается атомарно, а при failed real-start прежний last-known-good сохраняется и восстанавливается.
- Agent и XRay пишут эксплуатационные логи в stdout/stderr; настроена локальная Docker rotation `100m` × `10`, отдельный обязательный log-server не используется.

**Целевой результат:** ровно два Compose-сервиса VPN-ноды — `vpn-node` (Go agent + pinned XRay) и `decoy-site`; без `/var/run/docker.sock`; наружу опубликован только `443/tcp`; agent самостоятельно запускает и перезапускает дочерний XRay; логи идут в stdout/stderr с Docker rotation; конфигурация имеет revision/hash и applied/failed ack, записывается атомарно, проверяется через `xray run -test`, а last-known-good сохраняется.

**Исходные задачи шага:**

- Собрать новый `vpn-node` image с agent + pinned XRay.
- Реализовать agent как supervisor дочернего XRay; убрать Docker socket.
- Перевести Compose на внутреннюю сеть и единственный опубликованный `443/tcp`.
- Добавить revision/hash, первый push после hello, ack, atomic write, config test и last-known-good.
- Собрать минимальный реальный `decoy-site`.
- Настроить stdout/local logs и ротацию без отдельного обязательного log-server.

**Детализация реализации:**

1. **Образ и воспроизводимость.** В `vpn-node` должны находиться Go agent и XRay с явно закреплённой версией. Запуск ноды не должен скачивать непредсказуемую текущую версию XRay. Проверить, что собранный image действительно содержит нужные бинарные файлы и выбранную версию XRay.
2. **Supervisor вместо управления Docker.** Agent отвечает за запуск дочернего XRay, наблюдение за его завершением и контролируемый перезапуск. Reconnect панели и перезапуск процесса не должны оставлять дублирующиеся XRay-процессы или прекращать обслуживание без попытки восстановления. Управление жизненным циклом XRay выполняется внутри `vpn-node`, а не командами к Docker daemon.
3. **Ровно два сервиса и минимальная сетевая поверхность.** Compose VPN-ноды содержит только `vpn-node` и `decoy-site`. Сервисы связаны внутренней Docker-сетью. Единственная публикация наружу — `443/tcp`; decoy и любые управляющие порты не публикуются. Убрать host networking и лишние capabilities/mounts, если они не требуются фактической реализацией.
4. **Протокол конфигурации и подтверждения.** Для каждой конфигурации передавать и сохранять revision и hash, чтобы desired/applied состояние было наблюдаемым. Различать `applied` и `failed` ack; `failed` должен содержать полезную ошибку и не должен выглядеть для панели успешным применением. Не подтверждать применение до успешной валидации и фактического перехода на рабочую конфигурацию.
5. **Существующий initial push.** Панель уже отправляет initial `PushConfig` после `hello` в `backend/internal/agentstream/handler.go`. Сохранить этот поток, покрыть его проверкой reconnect/restart и не создавать параллельный или дублирующий push в другом месте.
6. **Безопасное применение конфигурации.** Новые данные сначала записывать во временный файл в том же месте назначения, затем атомарно заменять candidate config, чтобы процесс никогда не читал частично записанный файл. До смены активной конфигурации выполнять `xray run -test`. Повреждённый или непрошедший проверку candidate отклонять, отправлять `failed` ack и оставлять предыдущий рабочий XRay/config нетронутыми.
7. **Last-known-good.** Последняя успешно проверенная и применённая конфигурация должна переживать reconnect/restart. При недоступной панели нода продолжает работать на ней. Не заменять last-known-good непроверенными данными; после неудачного обновления сохранять возможность запуска предыдущей рабочей версии.
8. **Decoy.** Собран минимальный реальный статический `decoy-site`, доступный XRay по внутренней сети; внутренняя связь проверена. Сам по себе запущенный nginx не доказывает корректность маскировки: внешний REALITY client/TLS/HTTPS fallback probe с используемой версией XRay остаётся задачей Step 7.
9. **Логи.** Agent и XRay должны выводить эксплуатационно полезные сообщения в stdout/stderr. Настроить Docker log rotation, чтобы локальные логи не росли бесконечно. Отдельный обязательный `log-server` в двухконтейнерную ноду не добавлять.

**Почему удаление Docker socket критично для безопасности:**

`/var/run/docker.sock` — это управляющий API Docker daemon, а не обычный read-only системный файл. Процесс, способный обращаться к socket на Docker host, обычно может создавать привилегированные контейнеры, монтировать host filesystem, читать чужие контейнеры и секреты и фактически получить контроль над хостом. Если agent или XRay будет скомпрометирован при смонтированном socket, уязвимость одного VPN-контейнера превращается в компрометацию Docker host и соседних workloads. Удаление socket и перенос ответственности за XRay к in-container supervisor сокращают privileges и blast radius: нода управляет только собственным дочерним процессом и не получает административный API Docker. Недостаточно удалить только строку mount — нужно проверить отсутствие socket и любого альтернативного Docker API access, а также доказать, что запуск, restart и config apply работают без него.

**Выполненные локальные проверки:**

- `go test -race ./...` и `go vet ./...` прошли.
- Полный `TEST_DATABASE_URL=<isolated-loopback-DSN> go test -race -v ./internal/storage` прошёл без `SKIP` и `FAIL`, включая fresh/legacy schema 10 и node sync SQL.
- Compose config validation и изолированный E2E с временной fake panel и реальными двумя контейнерами подтвердили ровно два сервиса/контейнера, отсутствие Docker socket, единственный published `443/tcp`, nonroot-запуск и supervisor lifecycle XRay.
- Пустая нода автоматически получила initial config после `hello` и отправила `applied`; reconnect/restart прошли без duplicate same-hash restart, второго независимого push и потери last-known-good.
- Hash mismatch дал `failed`. XRay-invalid candidate дал `failed` с неизменными active config, state и PID работающего XRay.
- Отдельный failed real-start оставил старый last-known-good неизменным и восстановил его; последующий valid recovery получил `applied`. Идемпотентность применения подтверждена.
- Проверены внутренняя связь с decoy, listeners `443` и `127.0.0.1:10085`, stdout/stderr logs и настройки rotation. Лишних published ports нет.
- Temporary harness и все собственные Docker resources удалены после проверок.

**Подтверждённый локальный критерий:** новая пустая нода поднимается двумя контейнерами, автоматически получает config, переживает reconnect/restart, не принимает повреждённый config и не требует Docker socket.

**Ограничение статуса:** внешний REALITY client/TLS/HTTPS fallback probe не выполнялся и остаётся задачей Step 7. Ранее plaintext HTTP fallback вернул `400`; это не считается успешной проверкой fallback. Локальный статус не заявляет production rollout и не требует его для завершённости локального Step 3.

**Переход:** локальный барьер Step 3 пройден; Step 4 не начат. Результаты проверок и точные команды зафиксированы выше.

### Step 4. Построить админку клиентов по модели 3x-ui — не начат

- Расширить `devices` и ввести admin clients API.
- Вынести изменения VPN-доступа в единый provisioning service.
- Сделать Dashboard, Nodes и центральный экран Clients.
- Добавить create/edit/enable/disable/revoke, expiry/quota/reset, UUID rotation.
- Добавить VLESS URI, QR, config download и subscription link.
- Показывать desired/applied revision и ошибки sync в UI.
- Использовать `frontend/admin` как основу будущего единого `panel-web`.

**Готово, когда:** админ создаёт клиента в UI, получает рабочий QR, подключается реальным клиентом, видит трафик, а disable/revoke подтверждённо закрывает доступ.

### Step 5. Запустить прямые FI и DE

- Добавить корректные `country_code`, region, capacity, enabled/drain.
- Реализовать выбор ноды внутри выбранной страны.
- Развернуть независимо Финляндию и Германию.
- Проверить отсутствие VPN-трафика на control VPS.

**Готово, когда:** FI-клиент получает FI egress IP, DE-клиент — DE egress IP; выключенная/draining нода не получает новых клиентов; существующие клиенты корректно переназначаются только явной операцией.

### Step 6. Добавить каскад RU → FI

- Добавить `routes`, `route_id` у клиентов и служебный UUID маршрута.
- Расширить `xray.ConfigBuilder`: RU inbound + FI outbound, FI service client + direct outbound.
- Обновлять RU и FI как один маршрут с отдельными revision/ack для каждой ноды.
- Сначала реализовать `full`, затем `split_ru` с DNS/geo-тестами.
- Добавить UI маршрутов и отображение состояния обеих нод.
- Проверить failover/rollback при недоступной FI: не выдавать клиенту неподтверждённую рабочую конфигурацию.

**Готово, когда:** клиент подключается только к RU; в `full` внешний egress — FI; в `split_ru` проверенные RU-назначения выходят через RU, остальные через FI; отзыв клиента на RU закрывает доступ.

### Step 7. Довести decoy и защиту нод

- Наполнить сайты, вынести разные варианты контента в версионируемые образы.
- Проверить REALITY target и fallback внешними HTTPS-пробами.
- Настроить firewall, rate limits панели, credential rotation и безопасное обновление образов.
- Проверить отсутствие лишних открытых портов.

**Готово, когда:** проверки обычным браузером и TLS-сканером дают ожидаемый результат, VPN-клиенты продолжают работать, управляющие порты из интернета закрыты.

### Step 8. Перенести действующую установку без потери клиентов

- Развернуть новый control VPS рядом со старой системой.
- Перенести БД двумя наборами миграций и сохранить существующие UUID.
- Зарегистрировать существующую VPS как отдельную ноду либо постепенно заменить её FI-нодой.
- Перевести небольшую тестовую группу, затем остальных.
- Настроить новый домен/WSS и только после проверки отключить старую all-in-one панель.
- Сохранить rollback до завершения наблюдения.

**Готово, когда:** все активные клиенты управляются новой панелью, старые UUID работают или контролируемо перевыпущены, control VPS не пропускает VPN-трафик, rollback проверен.

### Step 9. Вернуться к пользовательскому кабинету и Kubernetes

- Перенести user screens в тот же `panel-web` под `/app`.
- Исправить авторизованную выдачу QR/file, multi-device и отображение лимитов.
- Добавить реальные платежи только после стабилизации provisioning.
- После стабильного Compose подготовить production-grade Kubernetes manifests; текущие minikube-файлы считать только черновиком.

**Критерий в источнике:** отдельный блок «Готово, когда» для Step 9 в `docs/TARGET_ARCHITECTURE.md:740-745` не задан. Не выдумывать формальный критерий; при его добавлении сначала синхронизировать источник и этот файл. До этого завершение шага должно опираться на проверяемые результаты всех четырёх перечисленных задач.

---

## EN — working rules and plan

### Language and style

- All user-facing responses in this project, including explanations, reports, questions, and final summaries, must be in Russian.
- Repository artifacts — code, identifiers, ordinary comments, log messages, tests, documentation, and commit/PR text — follow the existing conventions of the relevant part of the project. This file's bilingual format is an explicit exception for this file only, not a requirement to translate other artifacts.
- Do not change the language of existing code or comments unless separately required. Keep technical names, paths, commands, and identifiers in their original form.

### Mandatory working rules

- Make the minimum changes needed for the current task. Avoid incidental refactors, renames, reformatting, and edits outside the assigned scope.
- Before changing existing code, inspect neighboring implementations, dependencies, tests, and local instructions. Use established project patterns rather than introducing unnecessary abstractions.
- Run checks relevant to every change: unit/integration tests, race/vet, frontend build, Compose validation, or integration checks, depending on the affected area. Report exact commands and results; never present an unrun check as passed.
- Every plan step ends with a verifiable result. Do not move to the next step until the previous one has passed its tests and readiness criteria.
- Do not change production or real VPS hosts without separate explicit user confirmation for the specific action. Local verification is not permission for a production rollout. Do not disclose secrets, UUIDs, REALITY private keys, tokens, DSNs, or secret-bearing configuration contents.
- Do not run `git commit`, `git push`, `git reset`, `git rebase`, or other git mutations without a separate explicit user request. Read-only commands such as `git status` and `git diff` are allowed.
- Do not touch other agents' uncommitted changes or expand the assigned scope unnecessarily. List the files actually changed in the final report.
- `docs/TARGET_ARCHITECTURE.md` remains the source of the architectural plan. If a decision or step order changes, update the source first or at the same time and synchronize the relevant sections here; do not leave contradictory instructions.

### Current state and progression gate

- Step 0 has only a partial local result: the local OrbStack checks were completed, but the real VPS inventory has not, so the production baseline is not fully fixed.
- **Step 2 is locally complete:** the criterion stated in the source is supported by the checks listed below. This is not a production rollout: real VPS hosts were not changed and require a separate rollout after inventory/backup.
- **Step 3 is locally implemented and verified:** the local two-container node criterion is supported by the implementation and checks listed below. This is not a production rollout: production and real VPS hosts were not changed, and `vpn-step0` was not touched.
- **Step 4 has not started.** Local completion of Step 3 does not mean that any Step 4 tasks have been performed.
- The panel performs the initial configuration push after `hello` in `backend/internal/agentstream/handler.go`; this flow was preserved and verified across reconnect/restart, without a second independent or duplicate push.

### General sequencing principle

Every step must end with a verifiable result. Do not proceed to the next step until the previous one has passed its tests. A local status does not waive production-specific criteria involving a real VPS.

### Step 0. Fix the production baseline

**Local OrbStack status:**

- The control stack check (`admin-ui`, `user-ui`, API, PostgreSQL, Redis, NPM, `backup`) passed.
- The migration integration test passed: fresh installation, preservation of legacy data, and idempotency through version 8.
- A dump of the actually running stack was restored into an isolated database with matching row counts in `users`, `offerings`, and `auth_sessions`.
- The real VPS inventory has not yet been performed.

**Tasks:**

- Inventory the current VPS: image versions, XRay config without disclosing secrets, domains, ports, volumes, database schema, and UUID list.
- Create and verify a backup of the production database and configurations.
- Record which UUIDs/REALITY keys must be preserved to avoid reissuing client configurations.
- Add/run baseline Go tests, frontend build, and Compose config validation.

**Done when:** a restorable backup exists and the differences between the real VPS and the repository are mapped. Production remains unchanged.

### Step 1. Fix security and correctness in the current environment

- Remove Telegram auto-linking by unverified email; fix Telegram auth validation and freshness.
- Prohibit user self-provisioning without an active subscription.
- Separate access/refresh JWTs; implement refresh/revoke and status checks.
- Add missing fields/routes and a provisioning transaction.
- Fix country selection.
- Centralize enabled/user/subscription/expiry/traffic checks when generating XRay clients.
- Remove hardcoded secrets, close NPM admin access, and do not use the dev payment stub in production.
- Add a scheduler to recalculate expired subscriptions/clients.

**Done when:** tests prove that a blocked/expired/over-limit client disappears from the generated XRay config and that a client cannot be created without entitlement.

### Step 2. Split PostgreSQL into `vpn_admin` and `vpn_service`

**Tasks:**

- Use service `DATABASE_URL` and a separate `ADMIN_DATABASE_URL`, two pools, independent migration sets, and different DB/JWT credentials.
- Move admin identity/session/audit out of shared `users`; both databases have their own `auth_sessions`, and the shared `auth.SessionRepository` receives the appropriate pool.
- Migrate existing `role=admin` users to `admins` and leave customers in `vpn_service`; the `MigratePanel` and destructive 009 ordering is described in section 5.4 of the source.
- Remove cross-database FKs, including any link from `admin_audit_log.target_id` to service tables.
- Update health checks, backup/restore, and DB user privileges.
- Preserve the implemented wiring `config` → `MigratePanel` → repositories/token services → admin/customer HTTP routes and middleware; Admin UI uses `/api/v1/auth/admin/{login,refresh,logout}` and `/api/v1/admin/me`.
- On an existing PostgreSQL volume, manually run the documented init script before starting the updated panel while `POSTGRES_USER`/`POSTGRES_DB` still identify the legacy role/database; initdb runs automatically only on a fresh volume. Before destructive 009, resolve OAuth-only admins through controlled password recovery and explicitly reassign/delete admin-owned devices/subscriptions without silent deletion.

**Local status: the Step 2 criterion is complete. Checks produced these results:**

- Fresh/legacy `MigratePanel`, repeated migration and idempotency, OAuth-only/admin-resource blocking, same-physical-DB detection, and DSNs with the `postgresql` scheme passed against loopback PostgreSQL.
- `go test -race ./...` and `go vet ./...` passed.
- The existing `vpn-step0` was updated in place with volumes preserved; service schema is 9 and admin schema is 1. Admin and customer UUIDs were preserved, and the stack remains running.
- Admin/customer passwords are accepted only by their respective auth flow; cross-audience access is rejected. Refresh rotation and logout passed.
- Playwright admin login and same-origin API requests passed with zero console errors.
- Both backups were restored into separate empty databases; row counts and schema versions matched their sources.

**Confirmed local criterion:** admin auth works only with `vpn_admin`, customer/provisioning only with `vpn_service`, both databases restore from backup, and existing UUIDs are preserved.

**Status limitation:** real VPS hosts were not changed and require a separate production rollout after inventory/backup. Do not present local readiness as a completed production migration.

### Step 3. Build a reliable two-container node — locally implemented and verified

**Status:** local implementation and verification are complete, and the Step 3 criterion is met. Step 4 has not started. This is not a production rollout: production and real VPS hosts were not changed, and `vpn-step0` was not touched.

**Implemented result:**

- VPN-node Compose has exactly two services: `vpn-node` (Go agent + pinned XRay `26.11.9`) and `decoy-site`. Docker socket and Docker CLI are absent, only `443/tcp` is published externally, and the container runs as nonroot with `NET_BIND_SERVICE`.
- The agent supervises child XRay: it starts, monitors, and restarts the process itself without Docker API access.
- Configuration carries revision/hash and `applied`/`failed` ack. Stable empty-node hashing, per-node push ordering, reconnect on a full queue, and stale/conflicting revision guards are implemented.
- The candidate extension bug was found and fixed: the candidate now has a `.json` suffix and passes `xray run -test`. A real candidate startup occurs before switching active configuration; state is written atomically, and a failed real start preserves and restores the previous last-known-good configuration.
- Agent and XRay write operational logs to stdout/stderr; local Docker rotation is set to `100m` × `10`, with no separate mandatory log-server.

**Target result:** exactly two Compose services for the VPN node — `vpn-node` (Go agent + pinned XRay) and `decoy-site`; no `/var/run/docker.sock`; only `443/tcp` published externally; the agent starts and restarts the child XRay itself; logs go to stdout/stderr with Docker rotation; configuration has revision/hash and applied/failed ack, is written atomically, is validated with `xray run -test`, and retains a last-known-good configuration.

**Original step tasks:**

- Build a new `vpn-node` image with agent + pinned XRay.
- Implement the agent as a supervisor for child XRay; remove the Docker socket.
- Move Compose to an internal network with only `443/tcp` published.
- Add revision/hash, the first push after hello, ack, atomic write, config test, and last-known-good.
- Build a minimal real `decoy-site`.
- Configure stdout/local logs and rotation without a separate mandatory log-server.

**Implementation details:**

1. **Image and reproducibility.** `vpn-node` must contain the Go agent and an explicitly pinned XRay version. Node startup must not download an unpredictable current XRay release. Verify that the built image actually contains the required binaries and selected XRay version.
2. **Supervisor instead of Docker management.** The agent starts child XRay, observes its exit, and performs controlled restart. Panel reconnects and process restarts must not leave duplicate XRay processes or stop service without a recovery attempt. XRay lifecycle management happens inside `vpn-node`, not through commands to the Docker daemon.
3. **Exactly two services and a minimal network surface.** VPN-node Compose contains only `vpn-node` and `decoy-site`, connected by an internal Docker network. The only externally published endpoint is `443/tcp`; decoy and management ports are not published. Remove host networking and unnecessary capabilities/mounts unless the actual implementation requires them.
4. **Configuration protocol and acknowledgements.** Carry and persist a revision and hash for every configuration so desired/applied state is observable. Distinguish `applied` from `failed` ack; `failed` must include a useful error and must not look like successful application to the panel. Do not acknowledge application before validation succeeds and the working configuration actually changes.
5. **Existing initial push.** The panel already sends initial `PushConfig` after `hello` in `backend/internal/agentstream/handler.go`. Preserve this flow, verify it across reconnect/restart, and do not create a parallel or duplicate push elsewhere.
6. **Safe configuration application.** Write new data to a temporary file at the same destination first, then atomically replace the candidate config so no process reads a partially written file. Run `xray run -test` before switching the active configuration. Reject a corrupt candidate or one that fails validation, send a `failed` ack, and leave the previous working XRay/config untouched.
7. **Last-known-good.** The last successfully validated and applied configuration must survive reconnect/restart. The node keeps using it while the panel is unavailable. Never replace last-known-good with unvalidated data; after a failed update, retain the ability to start the previous working version.
8. **Decoy.** A minimal real static `decoy-site` is available to XRay over the internal network, and internal connectivity was verified. A running nginx alone does not prove correct camouflage: the external REALITY client/TLS/HTTPS fallback probe using the selected XRay version remains a Step 7 task.
9. **Logs.** Agent and XRay must emit operationally useful messages to stdout/stderr. Configure Docker log rotation so local logs cannot grow indefinitely. Do not add a separate mandatory `log-server` to the two-container node.

**Why removing the Docker socket is security-critical:**

`/var/run/docker.sock` is the Docker daemon control API, not an ordinary read-only system file. A process able to reach the socket on a Docker host can typically create privileged containers, mount the host filesystem, read other containers and secrets, and effectively take control of the host. If agent or XRay is compromised while the socket is mounted, a vulnerability in one VPN container becomes a compromise of the Docker host and neighboring workloads. Removing the socket and moving XRay lifecycle responsibility to an in-container supervisor reduces privileges and blast radius: the node manages only its own child process and receives no Docker administrative API. Removing only the mount line is insufficient; verify that neither the socket nor alternative Docker API access exists, and prove that startup, restart, and config application work without it.

**Completed local checks:**

- `go test -race ./...` and `go vet ./...` passed.
- The full `TEST_DATABASE_URL=<isolated-loopback-DSN> go test -race -v ./internal/storage` passed with no `SKIP` or `FAIL`, including fresh/legacy schema 10 and node sync SQL.
- Compose config validation and isolated E2E with a temporary fake panel and two real containers confirmed exactly two services/containers, no Docker socket, only `443/tcp` published, nonroot execution, and the XRay supervisor lifecycle.
- The empty node automatically received the initial config after `hello` and sent `applied`; reconnect/restart passed without a duplicate same-hash restart, a second independent push, or loss of last-known-good.
- Hash mismatch returned `failed`. An XRay-invalid candidate returned `failed` with the active config, state, and running XRay PID unchanged.
- A separate failed real start left the old last-known-good unchanged and restored it; the subsequent valid recovery returned `applied`. Application idempotency was confirmed.
- Internal decoy connectivity, listeners `443` and `127.0.0.1:10085`, stdout/stderr logs, and rotation settings were verified. No extra ports are published.
- The temporary harness and all owned Docker resources were removed after the checks.

**Confirmed local criterion:** a new empty node starts with two containers, automatically receives config, survives reconnect/restart, rejects a corrupt config, and does not require the Docker socket.

**Status limitation:** the external REALITY client/TLS/HTTPS fallback probe was not performed and remains a Step 7 task. Plaintext HTTP fallback previously returned `400`; this is not considered a successful fallback check. The local status neither claims a production rollout nor requires one for local Step 3 completion.

**Progression:** the local Step 3 gate has passed; Step 4 has not started. The verification results and exact commands are recorded above.

### Step 4. Build the client admin UI following the 3x-ui model — not started

- Extend `devices` and introduce an admin clients API.
- Put VPN access changes into a single provisioning service.
- Build Dashboard, Nodes, and a central Clients screen.
- Add create/edit/enable/disable/revoke, expiry/quota/reset, and UUID rotation.
- Add VLESS URI, QR, config download, and subscription link.
- Show desired/applied revision and sync errors in the UI.
- Use `frontend/admin` as the basis of the future unified `panel-web`.

**Done when:** an admin creates a client in the UI, obtains a working QR, connects with a real client, sees traffic, and disable/revoke verifiably closes access.

### Step 5. Launch direct FI and DE nodes

- Add correct `country_code`, region, capacity, and enabled/drain.
- Implement node selection within the chosen country.
- Deploy Finland and Germany independently.
- Verify that no VPN traffic passes through the control VPS.

**Done when:** an FI client gets an FI egress IP and a DE client gets a DE egress IP; a disabled/draining node receives no new clients; existing clients are correctly reassigned only by an explicit operation.

### Step 6. Add the RU → FI cascade

- Add `routes`, client `route_id`, and a service route UUID.
- Extend `xray.ConfigBuilder`: RU inbound + FI outbound, FI service client + direct outbound.
- Update RU and FI as one route with separate revision/ack for each node.
- Implement `full` first, then `split_ru` with DNS/geo tests.
- Add route UI and state display for both nodes.
- Verify failover/rollback when FI is unavailable: do not issue an unconfirmed working configuration to the client.

**Done when:** the client connects only to RU; in `full`, external egress is FI; in `split_ru`, verified RU destinations exit through RU and the rest through FI; revoking the client on RU closes access.

### Step 7. Finish decoy and node hardening

- Populate sites and put different content variants into versioned images.
- Verify REALITY target and fallback with external HTTPS probes.
- Configure firewall, panel rate limits, credential rotation, and safe image updates.
- Verify that no unnecessary ports are open.

**Done when:** ordinary-browser and TLS-scanner checks produce the expected result, VPN clients continue working, and management ports are closed from the internet.

### Step 8. Migrate the live installation without losing clients

- Deploy a new control VPS alongside the old system.
- Migrate the databases using two migration sets and preserve existing UUIDs.
- Register the existing VPS as a separate node or gradually replace it with an FI node.
- Move a small test group first, then everyone else.
- Configure the new domain/WSS and disable the old all-in-one panel only after verification.
- Preserve rollback until observation is complete.

**Done when:** all active clients are managed by the new panel, old UUIDs work or are controllably reissued, the control VPS carries no VPN traffic, and rollback is verified.

### Step 9. Return to the user cabinet and Kubernetes

- Move user screens into the same `panel-web` under `/app`.
- Fix authorized QR/file delivery, multi-device support, and limit display.
- Add real payments only after provisioning stabilizes.
- After Compose is stable, prepare production-grade Kubernetes manifests; treat current minikube files only as a draft.

**Criterion in the source:** `docs/TARGET_ARCHITECTURE.md:740-745` defines no separate "Done when" block for Step 9. Do not invent a formal criterion; if one is added, synchronize the source and this file first. Until then, completion must be based on verifiable results for all four listed tasks.
