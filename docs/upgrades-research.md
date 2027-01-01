# Как меняется Kubernetes от релиза к релизу и что из этого следует для кремния

Машина, у которой хранилище объектов, счётчик resourceVersion и раздача watch выполнены в неизменяемом кремнии, проживёт столько, сколько проживёт договор между kube-apiserver и его хранилищем. Всё остальное (схемы объектов, проверка, преобразование версий, контроллеры) предполагается держать в обновляемой микропрограмме и в ПЛИС. Поэтому вопрос этого документа формулируется так: что в Kubernetes меняется каждые четыре месяца, что меняется раз в несколько лет и что не менялось за всю историю проекта. Ответ собран из документации kubernetes.io (исходники сайта в репозитории kubernetes/website, ветка main на 02.01.2027), из кода kubernetes/kubernetes на тегах v1.30.0–v1.38.0, из KEP в kubernetes/enhancements и из кода etcd на теге v3.7.3. Все команды ниже воспроизводимы на частичном клоне репозитория (`git clone --filter=blob:none --no-checkout https://github.com/kubernetes/kubernetes.git`).

## 1. Частота релизов и срок поддержки

Kubernetes выпускает минорный релиз примерно три раза в год. Страница о процессе релиза говорит об этом прямо: "Kubernetes releases currently happen approximately three times per year." (https://kubernetes.io/releases/release/). Даты тегов за последние два с половиной года подтверждают ритм в четыре месяца:

| Тег | Дата тега | Тег | Дата тега |
|---|---|---|---|
| v1.30.0 | 2024-04-17 | v1.35.0 | 2025-12-17 |
| v1.31.0 | 2024-08-13 | v1.36.0 | 2026-04-22 |
| v1.32.0 | 2024-12-11 | v1.37.0 | 2026-08-26 |
| v1.33.0 | 2025-04-23 | v1.38.0 | 2026-12-16 |
| v1.34.0 | 2025-08-27 | | |

Команда: `for t in v1.30.0 … v1.38.0; do git for-each-ref --format='%(creatordate:short)' refs/tags/$t; done`.

Проект поддерживает ветки трёх последних минорных релизов: "The Kubernetes project maintains release branches for the most recent three minor releases" и "Kubernetes 1.19 and newer receive approximately 1 year of patch support" (https://kubernetes.io/releases/). Страница о патч-релизах уточняет срок по KEP-1498: "the Kubernetes Community will support active patch release series for a period of roughly fourteen (14) months. The first twelve months of this timeframe will be considered the standard period", после чего ветка два месяца находится в режиме сопровождения (https://kubernetes.io/releases/patch-releases/#support-period). Патч-релизы выходят ежемесячно: "Our typical patch release cadence is monthly." (там же).

Для аппаратуры это означает следующее. Если кремний привязан к одному минорному релизу, он получает исправления безопасности около 14 месяцев, после чего машина должна перейти на новый релиз. Значит, вопрос не в том, можно ли заморозить один релиз, а в том, какую часть машины переход на новый релиз затрагивает.

## 2. Политика расхождения версий

Политика расхождения версий (https://kubernetes.io/releases/version-skew-policy/) задаёт, какие компоненты могут работать на разных минорных версиях одновременно. Эта политика и есть граница, по которой кремний можно отделить от микропрограммы, потому что она определяет, какие компоненты обязаны обновляться вместе.

| Компонент | Правило (цитата) |
|---|---|
| kube-apiserver в HA-кластере | "the newest and oldest `kube-apiserver` instances must be within one minor version." |
| kubelet | "`kubelet` must not be newer than `kube-apiserver`." и "`kubelet` may be up to three minor versions older than `kube-apiserver`" |
| kube-proxy | "`kube-proxy` may be up to three minor versions older than `kube-apiserver`" и "may be up to three minor versions older or newer than the `kubelet` instance it runs alongside" |
| kube-controller-manager, kube-scheduler, cloud-controller-manager | "must not be newer than the `kube-apiserver` instances they communicate with. They are expected to match the `kube-apiserver` minor version, but may be up to one minor version older (to allow live upgrades)." |
| kubectl | "`kubectl` is supported within one minor version (older or newer) of `kube-apiserver`." |

Порядок обновления следует из этих правил. Сначала обновляются экземпляры kube-apiserver, причём по одной минорной версии за раз: "Project policies for API deprecation and API change guidelines require `kube-apiserver` to not skip minor versions when upgrading, even in single-instance clusters." Перед этим нужно убедиться, что admission webhooks готовы к новым версиям ресурсов: "The webhooks are able to handle any new versions of REST resources that will be sent to them, and any new fields added to existing versions". Затем обновляются kube-controller-manager, kube-scheduler и cloud-controller-manager, между которыми порядок не важен: "You can upgrade these components in any order, or even simultaneously." После них можно обновлять kubelet, причём только после вытеснения подов с узла: "In-place minor version `kubelet` upgrades are not supported." Политика не упоминает etcd: хранилище не входит в таблицу расхождения, и его версию задают отдельные требования (раздел 5).

Из этого складывается первый вывод для проекта. Контроллеры и скедулер обязаны отставать от API-сервера не более чем на одну минорную версию, а kubelet может отставать на три. Если микропрограмма API-сервера обновляется раз в четыре месяца, контроллеры в ПЛИС должны обновляться в том же окне, а карты расширения, которые играют роль kubelet и узлов, получают запас в 12 месяцев.

## 3. Политика устаревания API и удалённые API

Политика устаревания (https://kubernetes.io/docs/reference/using-api/deprecation-policy/, исходник `content/en/docs/reference/deprecation-policy.md`) содержит правила, от которых зависит долговечность формата хранения:

- "Rule #1: API elements may only be removed by incrementing the version of the API group." Поле, однажды добавленное в версию группы, нельзя удалить из этой версии, а его поведение нельзя существенно изменить.
- "Rule #2: API objects must be able to round-trip between API versions in a given release without information loss". Поэтому любая новая версия должна уметь преобразовываться в старую и обратно.
- "Rule #4a": "GA API versions may be marked as deprecated, but must not be removed within a major version of Kubernetes"; бета-версии устаревают не позже чем через "9 months or 3 minor releases after introduction" и перестают обслуживаться через "9 months or 3 minor releases after deprecation"; альфа-версии "may be removed in any release without prior deprecation notice". Отдельная сноска добавляет: "There are no current plans for a major version revision of Kubernetes that removes GA APIs."
- Примечание к правилу 4a важно для хранилища: "no API versions that have been persisted to storage may be removed. Serving REST endpoints for those versions may be disabled (subject to the deprecation timelines in this document), but the API server must remain capable of decoding/converting previously persisted data from storage."
- "Rule #4b: The "preferred" API version and the "storage version" for a given group may not advance until after a release has been made that supports both the new version and the previous version". Цель названа там же: пользователь должен иметь возможность обновиться и откатиться "without converting anything to the new API version".

Руководство по миграции с устаревших API (https://kubernetes.io/docs/reference/using-api/deprecation-guide/) перечисляет релизы, в которых перестали обслуживаться бета-версии: v1.16, v1.22, v1.25, v1.26, v1.27, v1.29 и v1.32. Последняя запись относится к v1.32: "The **flowcontrol.apiserver.k8s.io/v1beta3** API version of FlowSchema and PriorityLevelConfiguration is no longer served as of v1.32." С v1.33 по v1.38 руководство не называет ни одного снятого с обслуживания бета-API. Удаления в этом периоде касались только альфа-версий и исходных типов давно снятых API (раздел 4).

## 4. Измерение изменений API за восемь релизов

### 4.1. Метод

Для измерения выбраны файлы `staging/src/k8s.io/api/<группа>/<версия>/types.go` на тегах v1.30.0–v1.38.0, то есть определения встроенных типов Kubernetes. Группа-версия считается существующей, если у неё есть `types.go`. Видом (kind) считается структура верхнего уровня, в которую встроен `metav1.TypeMeta`, если её имя не кончается на `List`. Полем считается тройка «группа-версия, структура, JSON-имя поля». Метод не видит типов, описанных в других файлах пакета, и не различает, обслуживает ли API-сервер версию; поэтому удаление исходного типа из `k8s.io/api` может отставать от снятия API с обслуживания на несколько лет (так было с autoscaling/v2beta1 и v2beta2).

Команды:

```bash
cd kubernetes   # частичный клон
S=/tmp/apidiff; mkdir -p $S/types
TAGS="v1.30.0 v1.31.0 v1.32.0 v1.33.0 v1.34.0 v1.35.0 v1.36.0 v1.37.0 v1.38.0"
# догрузить все нужные blob одним запросом
for t in $TAGS; do git ls-tree -r $t -- staging/src/k8s.io/api | grep '/types\.go$' | awk '{print $3}'; done \
  | sort -u > $S/oids.txt
git -c fetch.negotiationAlgorithm=noop fetch -q origin $(cat $S/oids.txt)
# разложить types.go по тегам
for t in $TAGS; do git ls-tree -r $t -- staging/src/k8s.io/api | grep '/types\.go$' | \
  while read m ty oid p; do d=$S/types/$t/$(dirname ${p#staging/src/k8s.io/api/}); mkdir -p $d; git cat-file blob $oid > $d/types.go; done; done
VERBOSE=1 python3 -I apidiff.py $S/types $TAGS
```

Скрипт `apidiff.py` приведён в приложении в конце документа.

### 4.2. Результаты

Объём встроенного API по тегам:

| Тег | Групп-версий | Видов | Полей |
|---|---|---|---|
| v1.30.0 | 57 | 153 | 3198 |
| v1.31.0 | 58 | 155 | 3259 |
| v1.32.0 | 59 | 160 | 3366 |
| v1.33.0 | 60 | 169 | 3606 |
| v1.34.0 | 60 | 171 | 3736 |
| v1.35.0 | 60 | 172 | 3752 |
| v1.36.0 | 58 | 174 | 3709 |
| v1.37.0 | 60 | 182 | 4018 |
| v1.38.0 | 60 | 184 | 4104 |

Изменения между соседними тегами (плюс — добавлено, минус — удалено):

| Переход | +гв | −гв | +виды | −виды | +поля | −поля |
|---|---|---|---|---|---|---|
| v1.30 → v1.31 | 2 | 1 | 9 | 7 | 149 | 88 |
| v1.31 → v1.32 | 2 | 1 | 7 | 2 | 132 | 25 |
| v1.32 → v1.33 | 1 | 0 | 9 | 0 | 240 | 0 |
| v1.33 → v1.34 | 1 | 1 | 8 | 6 | 253 | 123 |
| v1.34 → v1.35 | 1 | 1 | 3 | 2 | 55 | 39 |
| v1.35 → v1.36 | 1 | 3 | 6 | 4 | 132 | 175 |
| v1.36 → v1.37 | 3 | 1 | 11 | 3 | 364 | 55 |
| v1.37 → v1.38 | 1 | 1 | 2 | 0 | 134 | 48 |
| **v1.30 → v1.38** | **10** | **7** | **45** | **14** | **1205** | **299** |

Большая часть этих чисел порождена копированием одних и тех же типов в новые версии: DRA прошла путь resource/v1alpha2 → v1alpha3 → v1beta1 → v1beta2 → v1, и каждая копия добавляет полный набор полей. Поэтому отдельно посчитаны изменения только в тех стабильных группах-версиях (вида `vN` без суффикса alpha или beta), которые уже существовали в v1.30:

| Переход | Добавлено полей в стабильных версиях | Удалено | Из них добавлено в core/v1 | Удалено из core/v1 |
|---|---|---|---|---|
| v1.30 → v1.31 | 28 | 3 | 20 | 3 |
| v1.31 → v1.32 | 3 | 0 | 3 | 0 |
| v1.32 → v1.33 | 29 | 0 | 6 | 0 |
| v1.33 → v1.34 | 30 | 0 | 25 | 0 |
| v1.34 → v1.35 | 9 | 0 | 8 | 0 |
| v1.35 → v1.36 | 41 | 4 | 10 | 4 |
| v1.36 → v1.37 | 107 | 6 | 36 | 3 |
| v1.37 → v1.38 | 75 | 14 | 19 | 14 |
| **v1.30 → v1.38** | **259** | **5** | **108** | **5** |

За восемь релизов в стабильные версии добавлено 259 полей, а в итоге удалено пять. Все пять удалений не нарушают правило 1: поля `ClaimSource.resourceClaimName`, `ClaimSource.resourceClaimTemplateName` и `PodResourceClaim.source` в core/v1 были альфа-полями ранней DRA, которые политика разрешает удалять, а `PodStatusResult` — внутренний тип, исчезнувший в v1.37. Промежуточные удаления внутри периода (например, 14 полей в переходе v1.37 → v1.38) относятся к альфа-полям, которые появились и исчезли между этими тегами.

Новые группы-версии за период: authorization/v1alpha1, coordination/v1alpha2, lifecycle/v1alpha1, resource/v1, resource/v1alpha3, resource/v1beta1, resource/v1beta2, scheduling/v1alpha3, storagemigration/v1, storagemigration/v1beta1. Исчезнувшие: apidiscovery/v2beta1, autoscaling/v2beta1, autoscaling/v2beta2, networking/v1alpha1, resource/v1alpha2, scheduling/v1alpha1, storagemigration/v1alpha1. Новые стабильные виды: MutatingAdmissionPolicy и MutatingAdmissionPolicyBinding (admissionregistration/v1, v1.36), ClusterTrustBundle и PodCertificateRequest (certificates/v1, v1.37), IPAddress и ServiceCIDR (networking/v1, v1.33), DeviceClass, ResourceClaim, ResourceClaimTemplate, ResourceSlice (resource/v1, v1.34), DeviceTaintRule (resource/v1, v1.37), VolumeAttributesClass (storage/v1, v1.34), StorageVersionMigration (storagemigration/v1, v1.37). Среди полей, добавленных в core/v1, есть `PodSpec.resources`, `PodSpec.hostnameOverride`, `PodSpec.schedulingGroup`, `PodSpec.podNetwork`, `PodStatus.observedGeneration`, `PodStatus.allocatedResources`, `ContainerStatus.stopSignal`, `NodeStatus.features`, `NodeStatus.declaredFeatures`.

### 4.3. Классификация изменений

Изменения делятся на три класса по тому, какой уровень машины их затрагивает.

**Только схема.** Новое поле или вид хранится как ещё один ключ с закодированным значением, и хранилищу безразлично, что внутри значения. Сюда относится почти всё из таблиц выше: 259 полей в стабильных версиях, 45 новых видов, все промежуточные версии DRA и Workload. Для кремния такие изменения невидимы, они целиком ложатся на микропрограмму (схемы, проверка, значения по умолчанию, преобразование версий).

**Изменённая семантика.** Поле остаётся на месте, но компоненты начинают его по-другому толковать или появляется новое поведение API-сервера поверх старых объектов. Примеры: обновление ресурсов пода на месте (`PodStatus.allocatedResources`, `PodStatus.resources`), MutatingAdmissionPolicy, ставшая стабильной в v1.36, условная авторизация (authorization/v1alpha1, AuthorizationConditionsReview, v1.38), процедура вытеснения через lifecycle/v1alpha1 Eviction и EvictionRequest (v1.37). Такие изменения затрагивают контроллеры, admission и авторизацию, то есть микропрограмму и ПЛИС, но не хранилище.

**Новая машинерия хранения и watch.** Это изменения в том, как API-сервер читает из хранилища и раздаёт события. Их немного, и они приходят долго: от альфы до стабильности проходит от трёх до одиннадцати релизов. Статусы ниже сверены с `staging/src/k8s.io/apiserver/pkg/features/kube_features.go` и `pkg/features/kube_features.go` на теге v1.38.0 и с файлами `kep.yaml` в kubernetes/enhancements.

| Механизм | KEP | Путь | Что требует от хранилища |
|---|---|---|---|
| Consistent reads from cache | KEP-2340 | alpha 1.28, beta 1.31, stable 1.34; gate `ConsistentListFromCache` заблокирован в 1.34 и удалён из таблицы к 1.38 | Текущую ревизию (одно чтение `Range` с `limit=1`) и уведомления о прогрессе watch (`RequestProgress`, `WithProgressNotify`); KEP: "In 99.9% of cases watch cache became fresh enough within 110ms." |
| WatchList (потоковое начальное состояние в watch) | KEP-3157 | alpha 1.27, beta 1.32 (в 1.33 выключен по умолчанию, в 1.34 снова включён), GA и заблокирован в 1.38 | Ничего нового: закладка конца начального состояния строится из ревизии и прогресса watch; API-сервер отвечает ошибкой, если хранилище не поддерживает `RequestWatchProgress` (`cacher/cacher.go:864`) |
| Snapshottable API server cache | KEP-4988 | alpha 1.33, beta 1.34 (`ListFromCacheSnapshot`, `DetectCacheInconsistency`) | Ничего нового, работа внутри кэша API-сервера |
| B-tree в кэше watch | — | beta 1.32, GA 1.33 (`BtreeWatchCache`) | Ничего нового |
| Storage Version Migrator в составе kube-controller-manager | KEP-4192 | alpha 1.30, beta 1.35, GA 1.37 (включён по умолчанию) | Перезапись объектов обычными `Txn` с условием на ModRevision; KEP объясняет зачем: "The simplest way to rewrite data is to issue no-op `update` requests" |
| RangeStream (потоковое чтение списков из etcd) | — | beta 1.37, включён по умолчанию (`EtcdRangeStream`) | Новый RPC etcd 3.7 `RangeStream`; при ответе `Unimplemented` API-сервер возвращается к постраничному `Range` |
| Sharded List and Watch | KEP-5866 | alpha 1.36, beta 1.38 | Ничего нового в хранилище; фильтрация по диапазонам хеша FNV-1a от поля метаданных (UID) выполняется в API-сервере |
| ConsistentGetFromCache | KEP-6404 | beta 1.38 | То же, что KEP-2340 |
| WatchCacheStallResume | KEP-6268 | beta 1.38 | Ничего нового |
| WatchFromStorageWithoutPrevKV | — | beta 1.38 | Меньше: кэш watch перестаёт запрашивать у etcd предыдущие значения (`prev_kv`) |

Требования к версии etcd менялись в том же темпе. Документация по etcd требует "The minimum recommended etcd versions to run in production are `3.4.29+` and `3.5.11+`." (https://kubernetes.io/docs/tasks/administer-cluster/configure-upgrade-etcd/). Код проверяет версию жёстче, потому что KEP-2340 и WatchList зависят от исправленного `RequestProgress`: функция `endpointSupportsRequestWatchProgress` в `staging/src/k8s.io/apiserver/pkg/storage/feature/feature_support_checker.go` возвращает false, если "ver.LessThan(v3_4_31) || ver.AtLeast(v3_5_0) && ver.LessThan(v3_5_13)", со ссылками на etcd-io/etcd#15220 и #17507. Версия etcd по умолчанию в kubeadm (`cmd/kubeadm/app/constants/constants.go`, `DefaultEtcdVersion`) росла так: 3.5.12 в v1.30, 3.5.16 в v1.32, 3.6.4 в v1.34, 3.6.8 в v1.36, 3.7.3 в v1.38; в v1.38 таблица `SupportedEtcdVersion` для 1.35, 1.36 и 1.37 тоже указывает 3.7.3-0. Клиент etcd в `go.mod` v1.38.0 — `go.etcd.io/etcd/client/v3 v3.7.3`.

## 5. Договор kube-apiserver v1.38.0 с etcd

Ниже перечислено всё, что kube-apiserver v1.38.0 отправляет в etcd. Источник — каталог `staging/src/k8s.io/apiserver/pkg/storage/etcd3` на теге v1.38.0, обёртка `go.etcd.io/etcd/client/v3/kubernetes/client.go` на теге etcd v3.7.3 и `staging/src/k8s.io/apiserver/pkg/storage/storagebackend/factory/etcd3.go`. Список получен командой:

```bash
git checkout v1.38.0 -- staging/src/k8s.io/apiserver/pkg/storage
cd staging/src/k8s.io/apiserver/pkg/storage
grep -nE 'clientv3\.|Kubernetes\.|\.Txn\(|\.Watch\(|RequestProgress|Compact\(|Grant\(|GetStream' \
  etcd3/store.go etcd3/watcher.go etcd3/compact.go etcd3/lease_manager.go storagebackend/factory/etcd3.go
```

| Операция API-сервера | RPC etcd и его форма | Где в коде |
|---|---|---|
| Get одного объекта | `Range(key, revision=R или 0, limit=1)` через `Kubernetes.Get` | `etcd3/store.go:257`, `:708`, `:1140`; обёртка `client/v3/kubernetes/client.go`: `k.KV.Get(ctx, key, clientv3.WithRev(opts.Revision), clientv3.WithLimit(1))` |
| Текущая ревизия (для consistent reads) | тот же `Range(key, limit=1)`, используется только `header.revision` | `etcd3/store.go` `GetCurrentResourceVersion` |
| Create | `Txn { If: mod_revision(key) = 0; Then: Put(key, value, lease=L или 0) }` через `Kubernetes.OptimisticPut(…, expectedRevision=0, …)` | `etcd3/store.go:336` |
| Update (GuaranteedUpdate) | `Txn { If: mod_revision(key) = R; Then: Put(key, value, lease); Else: Range(key) }` (ветка Else только при `GetOnFailure`) | `etcd3/store.go:545`; обёртка `OptimisticPut` |
| Delete | `Txn { If: mod_revision(key) = R; Then: DeleteRange(key); Else: Range(key) }` через `Kubernetes.OptimisticDelete` | `etcd3/store.go:409` |
| List постранично | `Range([start, prefixEnd), limit=N, revision=R)`; ответ несёт `count`; продолжение с ключа `last+"\x00"`, при фильтрации лимит удваивается до `maxLimit = 10000` | `etcd3/store.go:857` (`pagedChunks`), `:1057`; обёртка `Kubernetes.List` |
| List потоком (gate `EtcdRangeStream`) | `RangeStream([start, prefixEnd), revision=R, limit=N)`; при `codes.Unimplemented` — откат к постраничному `Range` | `etcd3/store.go:917–925` (`streamChunks`), `shouldStream` |
| Подсчёт объектов | `Range(prefix, count_only=true)` через `Kubernetes.Count` | `etcd3/store.go:640` |
| Оценка размера ресурса | `Range(prefix, keys_only=true)` | `etcd3/store.go:684` (`getKeys`) |
| Начальная синхронизация watch | `RangeStream` либо постраничный `Range(limit=defaultWatcherMaxLimit, revision=R)` | `etcd3/watcher.go:330–410` (`syncStreamRecursive`, `syncPaginated`) |
| Watch | `Watch(key, range_end=prefixEnd, start_revision=R+1, prev_kv=true, progress_notify=true)`; `prev_kv` не запрашивается, если включён `WatchFromStorageWithoutPrevKV`; контекст несёт требование лидера (`clientv3.WithRequireLeader`) | `etcd3/watcher.go:494–509`, `etcd3/store.go:1135` |
| Запрос прогресса watch | `WatchRequest{progress_request}` через `client.RequestProgress` | `etcd3/store.go:108`, `etcd3/watcher.go:316` |
| TTL объектов (Event) | `LeaseGrant(ttl)` с повторным использованием аренды; ключ пишется с `lease=ID` | `etcd3/lease_manager.go:109`, `etcd3/store.go:320–336` |
| Уплотнение (compaction) | `Txn { If: version("compact_rev_key") = V; Then: Put("compact_rev_key", rev); Else: Range("compact_rev_key") }`, затем `Compact(rev)`; раз в `DefaultCompactInterval = 5 * time.Minute`; наблюдение за ключом через `Watch("compact_rev_key", rev)` | `etcd3/compact.go:219–247`, `:269`; `storagebackend/config.go:39` |
| Проверка здоровья и готовности | `Range("/<prefix>/health")` и `Maintenance.Status(endpoint)` | `storagebackend/factory/etcd3.go:265`, `:278` |
| Проверка версии etcd | `Maintenance.Status` → поле `version` | `storage/feature/feature_support_checker.go:193` |

Чего в договоре нет, так же важно. API-сервер не использует ни отдельный `Put` вне транзакции, ни `DeleteRange` по диапазону, ни транзакции с несколькими ключами, ни сравнения по значению: единственные условия в `Compare` — равенство `mod_revision` одного ключа и равенство `version` для служебного ключа уплотнения. Он не использует аутентификацию etcd по пользователям и ролям, `LeaseKeepAlive` (аренды создаются и истекают), `Snapshot`, `Defragment`, `Hash`, `HashKV`, `MoveLeader` и API членства; этими RPC пользуются операторы etcd и инструменты резервного копирования, а не API-сервер. Опция `WithWatchBufLog` в `watcher.go:506` действует только внутри клиентской библиотеки (поле `watchBufLogEnabled` в `client/v3/watch.go` не передаётся по сети).

Тот же набор почти не менялся за восемь релизов. Сравнение вызовов в `etcd3/*.go` на четырёх тегах (команда: `git show $t:…/etcd3/store.go … | grep -oE 'clientv3\.With[A-Za-z]+|Kubernetes\.[A-Za-z]+|KV\.GetStream|…' | sort -u`) дало следующее:

| Тег | Что добавилось к набору v1.30.0 |
|---|---|
| v1.30.0 | `KV.Get` (Range) с `WithRev`, `WithLimit`, `WithRange`, `WithPrefix`, `WithCountOnly`; `KV.Txn` со сравнением `ModRevision` и `Version`; `Watch` с `WithPrevKV`, `WithProgressNotify`; `RequestProgress`; `Lease.Grant`; `Compact` |
| v1.33.0 | тот же набор RPC, вызовы обёрнуты интерфейсом `kubernetes.Interface` (Get, List, Count, OptimisticPut, OptimisticDelete) |
| v1.36.0 | `WithKeysOnly` для оценки размера ресурса |
| v1.38.0 | `KV.GetStream` (RPC `RangeStream`, etcd 3.7) с откатом на `Range` |

В протоколе etcd v3.7.3 (`api/etcdserverpb/rpc.proto`) `RangeStream` помечен как новый: "option (versionpb.etcd_version_msg) = "3.7";" и "This RPC is intentionally gRPC-only and does not provide a grpc-gateway REST mapping". Документация Kubernetes описывает откат так: "If the backend does not implement the `RangeStream` RPC, the API server detects the gRPC `Unimplemented` response and falls back to paginated reads." (https://kubernetes.io/docs/tasks/administer-cluster/configure-upgrade-etcd/#streaming-reads-from-etcd).

## 6. Выводы: как долго неизменяемый кремний хранилища и watch остаётся совместимым

Первый вывод касается схем. За восемь релизов (с апреля 2024 по декабрь 2026) встроенный API вырос с 153 до 184 видов и с 3198 до 4104 полей, а каждый релиз приносит от 55 до 364 новых полей. Если бы схемы объектов были зашиты в кремний, машина устаревала бы каждые четыре месяца. Поэтому схемы, проверка, значения по умолчанию и преобразование версий должны жить в обновляемой микропрограмме, а хранилище обязано обращаться со значением объекта как с непрозрачной строкой байтов. Так с ним обращается и etcd.

Второй вывод касается договора с хранилищем. Набор RPC, которые kube-apiserver отправляет в etcd, за восемь релизов расширился на одну необязательную операцию (`RangeStream`, с откатом на `Range`) и на один флаг чтения (`keys_only`). Форма записи не изменилась ни разу: одна транзакция на один ключ с условием на `mod_revision`. Форма watch тоже не изменилась: префикс, начальная ревизия, `prev_kv`, `progress_notify` и запрос прогресса. Кремний, реализующий `Range` (с `revision`, `limit`, `count_only`, `keys_only`), `Txn` с одним сравнением `mod_revision` или `version`, `Watch` с `prev_kv` и `progress_notify`, `progress_request`, `LeaseGrant`, `Compact` и `Status`, обслуживает kube-apiserver от v1.30 до v1.38 включительно, то есть как минимум 32 месяца подряд, а с откатом на `Range` обслуживает и v1.38.

Третий вывод касается того, где может сломаться совместимость. Все механизмы KEP-2340, KEP-3157, KEP-4988, KEP-5866, KEP-6404 и KEP-6268 перенесли работу из etcd в кэш API-сервера и требуют от хранилища только точной ревизии и своевременных уведомлений о прогрессе. Поэтому самое хрупкое место кремния — не формат данных, а точность семантики: ревизия должна расти строго монотонно и быть общей для всех ключей, уведомление о прогрессе не должно опережать уже разосланные события, а ошибка «ревизия уплотнена» должна возвращаться там же, где её вернул бы etcd. Ошибки etcd-io/etcd#15220 и #17507 показывают, что здесь ломался и сам etcd: Kubernetes до сих пор отказывается включать consistent reads на etcd старше 3.4.31 и 3.5.13.

Четвёртый вывод касается новых RPC. История даёт одно добавление обязательного для производительности RPC за восемь релизов, и оно пришло с откатом, то есть осталось необязательным. Если кремний отвечает `Unimplemented` на всё, чего не знает, API-сервер продолжает работать. Новые возможности хранилища имеет смысл добавлять через ПЛИС рядом с неизменяемым ядром: потоковое чтение, выдачу без `prev_kv`, будущие фильтры по хешу.

Пятый вывод касается хранимой версии объектов. Правило 4b и примечание к правилу 4a гарантируют, что API-сервер умеет читать всё, что когда-либо записал в хранилище, а StorageVersionMigration (стабилен с v1.37) переписывает объекты обычными условными транзакциями. Значит, миграция хранимой версии не требует от кремния никакой новой операции: это работа микропрограммы, которая читает ключ, преобразует значение и пишет его обратно с условием на `mod_revision`.

Шестой вывод касается срока жизни. Неизменяемый кремний хранилища и watch, сделанный по договору v1.38.0, переживает обновления микропрограммы API-сервера, пока проект не изменит форму записи или форму watch. За восемь релизов этого не произошло ни разу, а правила устаревания привязывают удаление стабильных API к смене основной версии, о которой в политике сказано: "There are no current plans for a major version revision of Kubernetes that removes GA APIs." Контроллеры и скедулер, которые по политике расхождения должны идти в ногу с API-сервером с отставанием не более одной версии, нужно держать в ПЛИС или микропрограмме, а карты расширения в роли kubelet получают запас в три минорных релиза, то есть около года.

## Приложение: скрипт apidiff.py

```python
#!/usr/bin/env python3
"""Count API surface in staging/src/k8s.io/api/**/types.go per tag and diff consecutive tags.
Usage: apidiff.py <root-with-tag-dirs> tag1 tag2 ...
Kind = top-level struct that embeds metav1.TypeMeta and whose name does not end in "List".
Field = (group/version, struct, json name) for every struct field with a json tag.
"""
import os, re, sys

root = sys.argv[1]
tags = sys.argv[2:]
struct_re = re.compile(r'^type (\w+) struct \{')
field_re = re.compile(r'`[^`]*json:"([^",]*)')

def parse(tag):
    kinds, fields, gvs = set(), set(), set()
    base = os.path.join(root, tag)
    for dp, _, fs in os.walk(base):
        if 'types.go' not in fs:
            continue
        gv = os.path.relpath(dp, base)
        gvs.add(gv)
        cur = None
        depth = 0
        for line in open(os.path.join(dp, 'types.go'), encoding='utf-8'):
            s = line.strip()
            if cur is None:
                m = struct_re.match(line)
                if m:
                    cur, depth, has_tm = m.group(1), 1, False
                continue
            if s.startswith('//'):
                continue
            depth += s.count('{') - s.count('}')
            if depth <= 0:
                if has_tm and not cur.endswith('List'):
                    kinds.add((gv, cur))
                cur = None
                continue
            if depth == 1:
                if 'metav1.TypeMeta' in s:
                    has_tm = True
                m = field_re.search(s)
                if m and m.group(1) not in ('', '-'):
                    fields.add((gv, cur, m.group(1)))
    return kinds, fields, gvs

data = {t: parse(t) for t in tags}
print('tag\tgroup-versions\tkinds\tfields')
for t in tags:
    k, f, g = data[t]
    print(f'{t}\t{len(g)}\t{len(k)}\t{len(f)}')
print()
print('from->to\t+gv\t-gv\t+kinds\t-kinds\t+fields\t-fields')
pairs = list(zip(tags, tags[1:])) + [(tags[0], tags[-1])]
for a, b in pairs:
    ka, fa, ga = data[a]; kb, fb, gb = data[b]
    print(f'{a}->{b}\t{len(gb-ga)}\t{len(ga-gb)}\t{len(kb-ka)}\t{len(ka-kb)}\t{len(fb-fa)}\t{len(fa-fb)}')
    if os.environ.get('VERBOSE'):
        for x in sorted(gb-ga): print('  +gv', x)
        for x in sorted(ga-gb): print('  -gv', x)
        for x in sorted(kb-ka): print('  +kind', '/'.join(x))
        for x in sorted(ka-kb): print('  -kind', '/'.join(x))
```

Подсчёт полей в стабильных версиях выполнен тем же разбором: из множества добавленных полей оставлены тройки, у которых группа-версия оканчивается на `/v<число>` и присутствует в v1.30.0.
