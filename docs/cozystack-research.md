# Cozystack на машине Kubernetes: как устроена установка и какие зацепки ей нужны

Cozystack — платформа для построения облаков поверх Kubernetes. Для проекта машины, у которой родное железо — Kubernetes, она служит проверкой второго уровня: если на машину можно поставить Cozystack без переделки, то машина превращается из «компьютера Kubernetes» в «компьютер платформы» с каталогом управляемых сервисов, тенантами, виртуальными машинами и вложенными кластерами. Этот документ описывает, как Cozystack устанавливается и из чего состоит, по коду на последнем теге, и выписывает все возможности Kubernetes, которые платформа требует от нижнего кластера. Этот список и есть перечень зацепок, которые машина обязана предоставить.

Источники: репозиторий https://github.com/cozystack/cozystack на теге **v1.8.1** (22.12.2026, последний релиз на 02.01.2027; команда `git for-each-ref --sort=-creatordate --format='%(refname:short) %(creatordate:short)' refs/tags | head`), документация https://cozystack.io/docs/v1.8/ (исходники в cozystack/website, `content/en/docs/v1.8`), а также живой кластер воркшопов, на котором запущен Cozystack v1.8.0 поверх Kubernetes v1.34.3 и который осмотрен только командами чтения (`kubectl --context admin@workshop get …`). Пути к файлам ниже указаны относительно корня репозитория на теге v1.8.1.

## 1. Модель установки

### 1.1. Оператор, Flux и пакеты

Установка начинается с одного Helm-чарта `packages/core/installer`. Он создаёт пространство имён `cozy-system` и развёртывание `cozystack-operator` (`packages/core/installer/templates/cozystack-operator.yaml`). Аргументы оператора показывают, что он делает сам: `--install-flux=true` ставит Flux, `--install-crds=true` применяет встроенные CRD через server-side apply ("The operator applies embedded CRDs via server-side apply on every startup, ensuring they stay up to date."), `--platform-source-url` указывает OCI-репозиторий с платформой, `--leader-elect=true` включает выбор лидера через Lease. Flux поставляется как `packages/core/flux-aio` с образами `helm-controller:v1.5.0`, `kustomize-controller:v1.8.0`, `source-controller:v1.8.0`, `notification-controller:v1.8.0` и `source-watcher:v2.1.0`.

Дальше платформа описывается двумя собственными CRD группы `cozystack.io/v1alpha1` (`api/v1alpha1/packagesource_types.go`, `api/v1alpha1/package_types.go`):

- **PackageSource** ссылается на источник Flux (`sourceRef`: `OCIRepository` `cozystack-packages`) и перечисляет варианты (`variants[]`), у каждого из которых есть зависимости (`dependsOn`), библиотеки (`libraries`) и компоненты (`components[]` с путём к чарту, пространством имён и именем релиза). В `packages/core/platform/sources/` лежит 110 таких описаний.
- **Package** включает PackageSource в выбранном варианте (`spec.variant`) и передаёт значения компонентам (`spec.components.<имя>.values`). Статус несёт `conditions` и состояние зависимостей.

Пример — `packages/core/platform/sources/postgres-application.yaml`: вариант `default` зависит от `cozystack.networking`, `cozystack.postgres-operator` и `cozystack.cozystack-engine` и состоит из двух компонентов, чарта приложения `apps/postgres` и чарта `system/postgres-rd`, который регистрирует тип приложения. Оператор превращает каждый Package в Flux HelmRelease; на живом кластере у каждого Package статус вида "reconciliation succeeded, generated 1 helmrelease(s)" (`kubectl get packages.cozystack.io`, 108 пакетов).

### 1.2. Бандлы и варианты

Главный пакет `cozystack.cozystack-platform` (`packages/core/platform`) собирает остальные в четыре бандла: `system`, `iaas`, `paas`, `naas` (`packages/core/platform/templates/bundles/*.yaml`). Вариант системного бандла определяет, что платформа приносит с собой, а что берёт у нижнего кластера (`packages/core/platform/values.yaml`, строка `variant: "isp-full" # Options: "isp-full", "isp-full-generic", "isp-hosted", "isp-slim", "isp-slim-generic", "isp-hosted-slim"`):

| Вариант | Что ставит Cozystack | Что должен дать нижний кластер |
|---|---|---|
| `isp-full` | Kube-OVN и Cilium (или экспериментальный cozyplane), LINSTOR, KubeVirt, все бандлы; узлы на Talos Linux | голые узлы Talos |
| `isp-full-generic` | то же для k3s, kubeadm, RKE2 | узлы Ubuntu 22.04+ или Debian 12+ с `nfs-common`, `open-iscsi`, `multipath-tools`, модулем `br_netfilter` и настройками sysctl |
| `isp-slim`, `isp-slim-generic` | базовая платформа, сеть на одном Cilium, остальное по списку `bundles.enabledPackages`; iaas запрещён | то же, плюс выделение `node.spec.podCIDR` в kube-controller-manager |
| `isp-hosted` | только control plane платформы: API, интерфейс, каталог paas и naas, вложенные кластеры; сеть — пакет-заглушка `noop` | CNI, хранилище, балансировщик нагрузки |
| `isp-hosted-slim` | минимальный вариант `isp-hosted` | то же |

Вариант `isp-hosted` отвечает на вопрос, можно ли превратить готовый Kubernetes в платформу без переделки. Документация говорит: "Cozystack can be installed as platform-as-a-service (PaaS) on top of an existing managed Kubernetes cluster, typically provisioned from a cloud provider. Variant `isp-hosted` is made for this use case. It can be used with kind and any cloud-based Kubernetes clusters." и "It does not include CNI plugins, virtualization, or storage." (https://cozystack.io/docs/v1.8/operations/configuration/variants/#isp-hosted). Требования к нижнему кластеру там же: "Listening address of some Kubernetes components must be changed from `localhost` to a routable address." и "Kubernetes API server must be reachable on `localhost`." Комментарий в `packages/core/platform/values-isp-hosted.yaml` объясняет устройство: системный бандл несёт «голову» данных (kubeovn, cilium, linstor) и «тело» control plane (cozystack-engine, cert-manager, prometheus-operator-crds, postgres-operator, objectstorage-controller, каталог приложений), и "Hosted drops the data-plane head only: the host already provides CNI, storage and virtualisation." Для generic-вариантов документация требует "Kubernetes v1.33 or newer: its Cluster API charts refuse to install on an older cluster." (https://cozystack.io/docs/v1.8/install/kubernetes/generic/).

Для машины Kubernetes это значит следующее: если машина сама даёт CNI, CSI и балансировщик нагрузки (карты расширения сети и хранилища), Cozystack ставится на неё в варианте `isp-hosted` одним чартом installer и одним объектом Package, а если машина даёт только «голые» узлы, подходит `isp-full-generic`, и тогда платформа приносит свою сеть и своё хранилище.

### 1.3. Агрегированный API-сервер cozystack-api

Пользователь работает с приложениями не через CRD, а через агрегированный API-сервер `cozystack-api` (`cmd/cozystack-api`, `pkg/apiserver`, `pkg/registry`). Чарт `packages/system/cozystack-api/templates/apiservice.yaml` регистрирует три объекта APIService с `groupPriorityMinimum: 1000`:

| Группа | Ресурсы (живой кластер, `kubectl api-resources --api-group=…`) | Где в коде |
|---|---|---|
| `apps.cozystack.io/v1alpha1` | по одному виду на каждое ApplicationDefinition: Postgres, Kafka, Tenant, Kubernetes, VMInstance и т. д. | `pkg/apis/apps/v1alpha1`, `pkg/registry/apps/application/rest.go` |
| `core.cozystack.io/v1alpha1` | `credentials`, `options`, `taps`, `tenantmodules`, `tenantnamespaces` (cluster-scoped), `tenantsecrets` | `pkg/apis/core/v1alpha1`, `pkg/registry/core/*` |
| `sdn.cozystack.io/v1alpha1` | `securitygroups` | `pkg/apis/sdn/v1alpha1/securitygroup_types.go` |

У группы `apps.cozystack.io` нет собственного хранилища. Комментарии в `pkg/registry/apps/application/rest.go` прямо описывают путь: "Create handles the creation of a new Application by converting it to a HelmRelease" (строка 174) и "Get retrieves an Application by converting the corresponding HelmRelease" (строка 298). На живом кластере цепочка прослеживается целиком: объект `postgreses.apps.cozystack.io` в `tenant-acme-nonprod` отображается в HelmRelease `postgres-<имя>` с `chartRef` на `ExternalArtifact` `cozystack-postgres-application-default-postgres` и метками `apps.cozystack.io/application.kind: Postgres`, а этот HelmRelease создаёт объект `clusters.postgresql.cnpg.io` CloudNativePG со статусом "Cluster in healthy state".

Для работы агрегированного сервера чарт выдаёт ему роль `system:auth-delegator` (`templates/auth-delegator.yaml`) и роль `extension-apiserver-authentication-reader` (`templates/auth-reader.yaml`), то есть сервер проверяет токены через TokenReview, права через SubjectAccessReview и читает сертификат front-proxy из `kube-system/extension-apiserver-authentication`.

### 1.4. ApplicationDefinition: как тип приложения попадает в API

Тип приложения описывается cluster-scoped CRD **ApplicationDefinition** (`applicationdefinitions.cozystack.io`, `api/v1alpha1/applicationdefinitions_types.go`). Его поля: `spec.application` (`kind`, `plural`, `singular`, `openAPISchema`), `spec.release` (`chartRef` на источник Flux, `labels`, `prefix` имени релиза, `waitStrategy`, `healthCheckExprs`), селекторы `secrets`, `services` и `ingresses`, блок `dashboard` (категория, иконка, теги) и блок `consumption` для учёта ресурсов. Такие объекты ставят чарты `packages/system/*-rd`.

Документация описывает, когда новый тип становится виден: "The aggregated API server (`cozystack-api`) lists every `ApplicationDefinition` **once at startup** and registers a matching resource under `apps.cozystack.io/v1alpha1`." Перезапуск выполняет отдельный контроллер: "on any change to the set it computes a SHA-256 checksum over the sorted definitions and writes it to the `cozystack.io/config-hash` annotation on the `cozy-system/cozystack-api` Deployment's pod template, which Kubernetes then reconciles as a rolling restart." (https://cozystack.io/docs/v1.8/cozystack-api/application-definitions/). Для машины это точная аналогия перечисления шины при загрузке: набор типов фиксируется при старте сервера, а «горячее подключение» нового типа требует повторного перечисления.

Тот же механизм принимает внешние каталоги. На живом кластере 113 ApplicationDefinition, и кроме стандартных видов группа `apps.cozystack.io` обслуживает виды сторонних пакетов (например, Amaenetes, Sheeternetes, Lakehouse, VllmInference), которые поставлены своими Package и PackageSource (`kubectl get applicationdefinitions --no-headers | wc -l`, `kubectl api-resources --api-group=apps.cozystack.io`). Пара «PackageSource плюс ApplicationDefinition» и есть программный аналог карты расширения: она приносит контроллер (оператор), чарт и новый вид в API.

### 1.5. Остальные собственные группы

Кроме перечисленных, код v1.8.1 объявляет CRD-группы `backups.cozystack.io` и `strategy.backups.cozystack.io` (резервное копирование, `api/backups`), `gateway.cozystack.io`, `internal.cozystack.io`, `local.sdn.cozystack.io` и группу миграций (`api/migration`), а также `etcd-operator.cozystack.io` собственного оператора etcd (`packages/system/etcd-operator`, "Cozystack etcd-operator (etcd-operator.cozystack.io/v1alpha2) controller-manager"). В `api/v1alpha1` кроме Package, PackageSource и ApplicationDefinition лежат CredentialTemplate, Workload и WorkloadMonitor.

## 2. Тенанты

Тенант — вид `Tenant` в `apps.cozystack.io` (чарт `packages/apps/tenant`). README чарта определяет его так: "A tenant is the main unit of security on the platform. The closest analogy would be Linux kernel namespaces." Тенанты вкладываются: корневой называется `tenant-root`, вложенный `foo` получает пространство имён `tenant-foo` и домен `foo.<домен родителя>`; "Higher-level tenants can view and manage the applications of all their children tenants." Вложенный тенант, у которого нет своих служб, пользуется службами родителя: "The Kubernetes cluster data will be stored in `etcd` for `tenant-u1`. Access to the cluster will be through the common `ingress` of `tenant-u1`." Какие службы свои, задают параметры `etcd`, `monitoring`, `ingress`, `gateway`, `seaweedfs`, `computeplane`, а выбор записывается метками пространства имён `namespace.cozystack.io/etcd`, `…/ingress`, `…/gateway`, `…/monitoring`, `…/seaweedfs`, `…/host` (`packages/apps/tenant/templates/namespace.yaml`).

Изоляция тенанта складывается из пяти механизмов (`packages/apps/tenant/templates/`): отдельное пространство имён; четыре уровня доступа через RoleBinding на роли `<тенант>-view`, `<тенант>-use`, `<тенант>-admin`, `<тенант>-super-admin`; ResourceQuota и LimitRange (`quota.yaml`); сетевые политики Cilium (в `networkpolicy.yaml` 12 объектов CiliumNetworkPolicy и 5 CiliumClusterwideNetworkPolicy); а также проверки ValidatingAdmissionPolicy в `packages/system/cozystack-basics/templates/` (`tenant-namespace-delete-policy.yaml`, `ingress-hostname-policy.yaml`, `gateway-hostname-policy.yaml`, `route-hostname-policy.yaml`, `database-external-tls-policy.yaml`, `scheduling-class-policy.yaml`). На вариантах `isp-hosted` сетевая изоляция зависит от нижнего кластера: "On a host without Cilium, tenants get no network isolation from Cozystack, and isolating them is up to the host." (README чарта tenant). Для кода недоверенных приложений в v1.8.1 появился вид ComputePlane — "a single-tenant, Cozystack-managed cluster for untrusted-code applications"; автоматическое размещение приложений на нём README описывает как запланированное.

## 3. Каталог приложений

Каталог на теге v1.8.1 — это 32 ApplicationDefinition в `packages/system/*-rd/cozyrds/*.yaml`, сгруппированные по категориям из поля `dashboard.category` (команда: `for f in packages/system/*-rd/cozyrds/*.yaml; do grep -m1 -E '^\s+kind: [A-Z]' $f; grep -m1 'category:' $f; done`). Для управляемых сервисов в таблице указано, чем сервис реализован внутри (вендоренный чарт оператора в `packages/system/<оператор>/charts/` и версия из его `Chart.yaml`, либо API, которые использует чарт приложения).

| Вид в API | Категория | Чем реализован |
|---|---|---|
| Postgres | PaaS | CloudNativePG 1.30.0 (`postgres-operator/charts/cloudnative-pg`) и plugin-barman-cloud |
| MariaDB | PaaS | mariadb-operator (`k8s.mariadb.com`) |
| MongoDB | PaaS | Percona psmdb-operator (`psmdb.percona.com`) |
| Kafka | PaaS | Strimzi 1.3.1 (`kafka.strimzi.io`) |
| Redis | PaaS | redis-operator 1.3.0 из freshworks (`databases.spotahome.com/v1`) |
| Valkey | PaaS | тот же оператор с `spec.engine: Valkey` (README: "the official `valkey/valkey` image is used directly") |
| ClickHouse | PaaS | Altinity clickhouse-operator (`clickhouse.altinity.com`, `clickhouse-keeper.altinity.com`) |
| RabbitMQ | PaaS | RabbitMQ cluster operator (`rabbitmq.com/v1beta1`) |
| NATS | PaaS | чарт NATS через HelmRelease |
| FoundationDB | PaaS | fdb-operator |
| OpenSearch | PaaS | opensearch-operator (`opensearch.opster.io`) |
| Qdrant | PaaS | чарт Qdrant через HelmRelease |
| OpenBAO | PaaS | чарт OpenBao через HelmRelease |
| Harbor | PaaS | чарт Harbor |
| Kubernetes, KubernetesNodes | IaaS | Kamaji (`KamajiControlPlane`) и Cluster API (`Cluster`, `MachineDeployment`, `MachineHealthCheck`, провайдеры KubeVirt и Proxmox) |
| VMInstance, VMDisk | IaaS | KubeVirt 1.9.0 (`kubevirt.io/v1`), CDI 1.66.1 (`cdi.kubevirt.io/v1beta1`) |
| VirtualPrivateCloud | IaaS | Kube-OVN (`kubeovn.io/v1`) и Multus (`k8s.cni.cncf.io/v1`) |
| Bucket | IaaS | COSI (`objectstorage.k8s.io/v1alpha1`) поверх SeaweedFS |
| TCPBalancer | NaaS | HAProxy ("Managed TCP Load Balancer Service efficiently utilizes HAProxy") |
| VPN | NaaS | сервер с клиентами Shadowsocks (ссылка в README) |
| ExternalDNS | Networking | external-dns |
| Tenant, Etcd, Ingress, Monitoring, SeaweedFS, Info, BootBox, ComputePlane | Administration | службы тенанта: собственный etcd-operator, ingress-nginx или Gateway API, VictoriaMetrics и Grafana, SeaweedFS 4.48 (топологии `Simple`, `MultiZone`, `Client`, по умолчанию `replicationFactor: 2`) |

Вложенные кластеры Kubernetes описаны в `packages/apps/kubernetes/README.md`: "The control plane runs in containers in the management cluster, and the worker nodes are virtual machines, grouped into pools that are separate `KubernetesNodes` resources." и "Users choose the Kubernetes minor version, from 1.31 to 1.35". Файл `packages/apps/kubernetes/files/versions.yaml` закрепляет патч-версии: v1.31.14, v1.32.13, v1.33.13, v1.34.9, v1.35.6. Данные control plane вложенного кластера хранятся в etcd тенанта, который создаёт etcd-operator Cozystack.

## 4. Инфраструктурные слои

| Слой | Компонент и версия на v1.8.1 | Файл |
|---|---|---|
| Сеть | Kube-OVN v1.15.26 как фабрика и Cilium 1.20.2 (вариант `kubeovn-cilium` по умолчанию); экспериментальный cozyplane на eBPF без Cilium и без kube-proxy; MetalLB или анонсы Cilium L2 | `packages/system/kubeovn/charts/kube-ovn/Chart.yaml`, `packages/system/cilium/charts/cilium/Chart.yaml`, `packages/core/platform/values.yaml` (`networkingVariant`) |
| Хранилище | LINSTOR и DRBD через Piraeus operator v2.12.1; экспериментальный blockstor ("A LINSTOR-API-compatible control plane serving the same CSI driver and StorageClasses"); отдельный расширитель скедулера `linstor-scheduler` | `packages/system/piraeus-operator`, `packages/core/platform/values.yaml` (`storage.backend`) |
| Виртуализация | KubeVirt 1.9.0, CDI 1.66.1, GPU через gpu-operator (варианты `default` с vfio-pci, `vgpu`, `container`) | `packages/system/kubevirt-operator`, `packages/system/kubevirt-cdi-operator`, `values.yaml` (`gpuOperatorVariant`) |
| Вложенные кластеры | Kamaji, Cluster API operator, провайдеры kubeadm-bootstrap, Talos-bootstrap, KubeVirt, Proxmox, in-cluster IPAM | `packages/system/kamaji`, `packages/system/capi-*` |
| Мониторинг | VictoriaMetrics operator, Grafana operator, metrics-server, WorkloadMonitor Cozystack | `packages/extra/monitoring`, `packages/system/victoria-metrics-operator`, `packages/system/grafana-operator` |
| Интерфейс | `cozystack-ui` (console) и `token-proxy`, вход через Keycloak | `packages/system/dashboard/values.yaml` |
| Скедулер | второй профиль `cozystack-scheduler` с плагинами `CozystackInterPodAffinity`, `CozystackNodeAffinity`, `CozystackPodTopologySpread`, `CozystackSchedulingClass` на фазах preFilter, filter, preScore и score и с расширителями | `packages/system/cozystack-scheduler/charts/cozystack-scheduler/templates/configmap.yaml` |
| Доставка | Flux и flux-shard-operator, который "Spreads tenant HelmReleases across multiple helm-controller shards so a noisy tenant … cannot degrade the others" | `packages/core/flux-aio`, `packages/system/flux-shard-operator/README.md` |
| Метки происхождения | lineage-controller-webhook, "a mutating admission webhook that stamps "lineage" labels onto tenant workloads, linking each resource back to the Cozystack `Application` that ultimately owns it" | `packages/system/lineage-controller-webhook/README.md` |

## 5. Что Cozystack требует от нижнего кластера

Ниже — перечень возможностей Kubernetes, без которых Cozystack не ставится или не работает. Перечень собран по коду и чартам v1.8.1 и сверен с живым кластером. Количество объектов по видам получено командой `grep -rhoE '^kind: (…)\s*$' --include='*.yaml' --include='*.tpl' packages | sort | uniq -c` (учитываются и вендоренные чарты; шаблонные имена видов не попадают в подсчёт).

| Зацепка | Зачем она Cozystack | Подтверждение |
|---|---|---|
| API Aggregation Layer (APIService, front-proxy с request-header CA, делегирование TokenReview и SubjectAccessReview) | `cozystack-api` обслуживает `apps`, `core`, `sdn.cozystack.io`; кроме него APIService регистрируют metrics-server (`metrics.k8s.io`), KEDA, KubeVirt (`subresources.kubevirt.io`) и CDI (`upload.cdi.kubevirt.io`) | `packages/system/cozystack-api/templates/apiservice.yaml`; на живом кластере 8 APIService не из API-сервера (`kubectl get apiservices \| grep -v Local`) |
| CustomResourceDefinition со структурными схемами и server-side apply | оператор применяет встроенные CRD через server-side apply; все операторы каталога приносят свои CRD | 355 документов `kind: CustomResourceDefinition` в чартах; 395 CRD на живом кластере (`kubectl get crd --no-headers \| wc -l`), крупнейшие группы: `internal.linstor.linbit.com` (36), `operator.victoriametrics.com` (23), `kubeovn.io` (21), `rabbitmq.com` (14), `cilium.io` (13) |
| Admission webhooks | lineage-controller-webhook (mutating и validating), kubeovn-webhook, flux-shard-operator, webhooks операторов и Cluster API | 16 MutatingWebhookConfiguration и 22 ValidatingWebhookConfiguration в чартах; 19 и 26 на живом кластере |
| ValidatingAdmissionPolicy и CEL | политики тенантов, имён хостов, защиты от удаления (`packages/core/platform/templates/deletion-protection.yaml`) | 18 политик и 18 привязок в чартах, 17 политик на живом кластере |
| RBAC | четыре уровня доступа тенанта, роли операторов, `system:auth-delegator` | 237 ClusterRole, 202 ClusterRoleBinding, 162 Role, 184 RoleBinding в чартах |
| Пространства имён с метками, ResourceQuota, LimitRange | граница тенанта, квоты, наследование служб | `packages/apps/tenant/templates/namespace.yaml`, `quota.yaml` |
| Lease и выбор лидера | `cozystack-operator`, `cozystack-scheduler` и все контроллеры | аргумент `--leader-elect=true`; `leaderElection` в `KubeSchedulerConfiguration` |
| Несколько профилей скедулера, плагины и расширители | `cozystack-scheduler` с собственными плагинами и расширителем LINSTOR | `packages/system/cozystack-scheduler/charts/cozystack-scheduler/templates/configmap.yaml` |
| CNI с API сетевых политик Cilium (на вариантах full и slim Cozystack ставит его сам) | изоляция тенантов, SecurityGroup | 21 CiliumNetworkPolicy и 13 CiliumClusterwideNetworkPolicy в чартах |
| Multus и вторичные сети | VirtualPrivateCloud и сети ВМ | `packages/system/multus`, `packages/apps/vpc/templates` (`k8s.cni.cncf.io/v1`) |
| Service типа LoadBalancer | публикация API, интерфейса, приложений тенантов | MetalLB в `packages/system/metallb`; на slim — анонсы Cilium L2; на hosted — балансировщик нижнего кластера |
| Gateway API и Ingress | вход в тенанты | `packages/system/gateway-api-crds`, `ingress-nginx`; 1 GatewayClass, 16 HTTPRoute, 33 Ingress в чартах |
| CSI, StorageClass, VolumeSnapshot, CSIDriver | тома приложений и дисков ВМ, резервные копии | 6 StorageClass, 4 VolumeSnapshotClass, 3 CSIDriver в чартах; `snapshot-controller` |
| COSI (`objectstorage.k8s.io`) | вид Bucket | `packages/system/objectstorage-controller/templates/controller.yaml` |
| Привилегированные поды, доступ к устройствам и модулям ядра | DRBD, Kube-OVN, Cilium, KubeVirt (`/dev/kvm`), проброс PCI-устройств GPU | флаг `privileged` в `PackageSource` (`api/v1alpha1/packagesource_types.go`); требования к узлам в https://cozystack.io/docs/v1.8/install/kubernetes/generic/ |
| RuntimeClass, PriorityClass, PodDisruptionBudget, FlowSchema | изоляция рабочих нагрузок, порядок вытеснения, защита API от перегрузки интерфейсом | 1 RuntimeClass, 1 PriorityClass, 55 PodDisruptionBudget, 1 FlowSchema (`packages/system/dashboard/templates/flowschema.yaml`) |
| HPA, VPA, метрики | автомасштабирование служб платформы | 5 HorizontalPodAutoscaler, 21 VerticalPodAutoscaler, metrics-server |
| Job и CronJob | миграции платформы, хуки Helm, очистка | 72 Job и 6 CronJob в чартах; миграции до номера 65 (`migrations.targetVersion: 65` в `packages/core/platform/values.yaml`) |
| Версия Kubernetes | Cluster API отказывается ставиться на кластер старше 1.33 | https://cozystack.io/docs/v1.8/install/kubernetes/generic/ |

Из таблицы видно, что Cozystack не использует никаких закрытых интерфейсов: всё, что ему нужно, входит в стандартный API Kubernetes (агрегация, CRD, admission, RBAC, скедулер с профилями) или в договоры, которые в проекте кремния уже отнесены к картам расширения (CNI, CSI, COSI, Gateway API, балансировщик нагрузки, устройства). Отсюда следует, что машина Kubernetes, которая проходит тесты соответствия и предоставляет API Aggregation Layer, admission webhooks с вызовом внешних серверов, профили скедулера и карты сети, хранилища и балансировщика, принимает Cozystack в варианте `isp-hosted` без изменений в его коде. Вариант `isp-full-generic` требует от машины больше: узлов, на которых Cozystack может запустить привилегированные поды с модулями ядра DRBD и Open vSwitch и доступом к `/dev/kvm`.

## 6. Соответствие частей Cozystack частям машины

| Часть Cozystack | Чем она является в машине Kubernetes |
|---|---|
| Package и PackageSource | описание карты расширения: что ставить, в каком варианте, от чего зависит |
| ApplicationDefinition | дескриптор устройства, по которому `cozystack-api` при старте регистрирует новый вид (аналог перечисления шины) |
| `cozystack-api` | микропрограмма, отображающая виды приложений на HelmRelease без собственного хранилища |
| Операторы (CloudNativePG, Strimzi, KubeVirt и др.) | контроллеры карт управляемых сервисов; кандидаты в ПЛИС или в процессоры на самих картах |
| Tenant | аппаратный домен изоляции: пространство имён, квоты, политики сети и admission |
| Flux и flux-shard-operator | карта GitOps |
| LINSTOR, SeaweedFS, COSI | карта хранилища |
| Kube-OVN, Cilium, MetalLB, Gateway API | карта сети |
| VictoriaMetrics, Grafana, WorkloadMonitor | карта наблюдаемости |
| Kamaji и Cluster API | «машина в машине»: вложенный control plane, которому нужен etcd тенанта, то есть ещё один экземпляр кремния хранилища |
