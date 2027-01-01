# Session log — kube-silicon / siliconetes (started 2027-01-01)

## Цель
Компьютер, у которого «родное железо» — Kubernetes: дизайн семейства микросхем и всей машины (от транзисторов
до kubectl apply), RTL → вентили → топология sky130 → SPICE, эмулятор всей машины, проходящий конформанс;
карты расширения по функциям (сеть, хранилище, политики, идентичность, наблюдаемость, GitOps, устройства),
горячее подключение GPU, обновление версий Kubernetes. Статью пишет главная сессия позже.

## Текущее состояние
- Репозиторий: ~/projects/infra-tomorrow/kube-silicon (локальный git, на GitHub ещё нет; имя tym83/siliconetes).
- Кластер воркшопов: tenant-physis завис в Terminating (финализаторы robotlb на services), поэтому создан
  отдельный тенант `silicon` (tenant-root/Tenant silicon, квота 48 CPU / 96 Gi) → namespace tenant-silicon.
- ВМ стенда: VMInstance `stand` (16 CPU, 40 Gi, Ubuntu 24.04, docker, kind, verilator, yosys, ngspice) в tenant-silicon.
- Помощники (фоновые агенты): prior art → prior-art.md; исследование обновлений и DRA → docs/upgrades-research.md;
  RTL-A (sha1, sha256, yaml, recon, sched, netcard); RTL-B (xbus, gpu, evt, boot, uart, rtc).
- Сам: OSE (хранилище объектов в RTL), оболочка etcd v3 на Go поверх Verilator-модели, стенд kind с внешним etcd = чип.

## Следующий шаг
Написать rtl/ose и harness, поднять эмулятор, отдать его kubectl.

## Журнал
### 23:40 — старт
Прочитан контекст, поставлены четыре помощника, создан тенант silicon и ВМ stand.
