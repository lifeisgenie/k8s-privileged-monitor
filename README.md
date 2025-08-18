# k8s-privileged-monitor

쿠버네티스 노드에 **privileged DaemonSet**를 배포해, **metrics-server / Prometheus / Grafana 없이** 노드·포드·네임스페이스·디플로이먼트 단위의 **CPU/메모리/디스크 I/O/네트워크** 자원을 수집·제공하는 경량 모니터링 에이전트입니다.

- 수집 주기: **1초**
- 보존: **최근 300초(약 5분)** 시계열 (in-memory ring buffer)
- API: **REST** (`/api/...`), 시계열은 `?window=<초>` 지원  
- cgroup **v1/v2 자동 감지** 및 각 버전에 맞는 파일에서 직접 수집
- **호스트 네임스페이스 접근**: `hostPID`, `hostNetwork`, `/sys` read-only 마운트

---

## 1. Introduction

### 목표
- **쿠버네티스 클러스터 리소스 모니터링 서비스 개발**
- 모니터링 대상: **노드**, **포드**, **네임스페이스**, **ReplicaSet/Deployment**
- 제약: **metrics-server, Prometheus/Grafana 금지** → **privileged DaemonSet**로 직접 수집

### 수집 지표
- **CPU**: cgroup 누적 사용량을 이용해 초당 **mCPU** 환산  
  - v2: `/sys/fs/cgroup/cpu.stat (usage_usec)`  
  - v1: `/sys/fs/cgroup/cpu,cpuacct/cpuacct.usage (ns)`
- **메모리**:  
  - v2: `memory.current`  
  - v1: `memory.usage_in_bytes`
- **디스크 I/O**(바이트):  
  - v2: `io.stat (rbytes/wbytes 합산)`  
  - v1: `blkio.throttle.io_service_bytes (Read/Write)`
- **네트워크**(바이트):  
  - **노드**: `/proc/net/dev` (lo 제외 합산)  
  - **포드**: pause PID(우선), 없으면 cgroup 포함 프로세스의 `/proc/<pid>/net/dev`

> 주의: 일부 **컨트롤 플레인/정적 파드**는 호스트 네트워크/프로세스 특성으로 특정 지표가 **0**으로 보일 수 있습니다(기능 이상 아님).

---

## 2. 디렉토리 구조

```
k8s-privileged-monitor/
├── cmd/
│   └── agent/
│       └── main.go           # 엔트리포인트: 샘플러 주기 실행 + HTTP 서버
├── pkg/
│   ├── agg/                  # 시계열 저장소 (ring buffer, key별 윈도우 조회)
│   │   └── agg.go
│   ├── api/                  # REST 핸들러 (노드/포드/네임스페이스/디플로이먼트)
│   │   └── server.go
│   ├── cgroup/               # cgroup v1/v2 감지 및 파일 파서
│   │   ├── detect.go
│   │   └── read.go
│   ├── indexer/              # client-go informer로 Pod/RS/Deployment 인덱싱
│   │   └── indexer.go
│   ├── sampler/              # 1초 주기 수집(노드/포드)
│   │   └── sampler.go
│   └── types/                # 공용 타입(키/메트릭)
│       └── types.go
├── k8s/
│   └── monitor.yaml          # ServiceAccount/RBAC + DaemonSet + Service
├── Dockerfile
├── go.mod
└── README.md                 # (현재 문서)
```

---

## 3. 요구사항 / 전제

- Kubernetes 1.2x+ (containerd 사용 가정)  
- `kubectl` 접근 가능
- 노드에서 `/sys` 접근 가능, **privileged 컨테이너 허용**
- (로컬 빌드 시) Go **1.22.x**, Docker

---

## 4. 로컬 빌드 환경 준비 (Go & Docker 설치)

아래 명령을 **순서대로 실행**해 로컬 빌드 환경을 구성합니다.

```bash
sudo apt-get update

# 최신 Go 설치 (1.22.6 예시)
cd /tmp
wget -q https://go.dev/dl/go1.22.6.linux-amd64.tar.gz
sudo tar -C /usr/local -xzf go1.22.6.linux-amd64.tar.gz

# PATH 등록
echo 'export PATH=/usr/local/go/bin:$PATH' >> ~/.bashrc
source ~/.bashrc

cd ~/k8s-privileged-monitor

# (네트워크 이슈 대비) 모듈 프록시 설정
go env -w GOPROXY=https://proxy.golang.org,direct

# 의존성 정리 + go.sum 생성
go mod tidy

# docker 그룹에 현재 사용자 추가
sudo usermod -aG docker $USER

# 현재 쉘에 그룹 적용
newgrp docker

# 도커 데몬 확인/시작
sudo systemctl enable --now docker
sudo systemctl status docker --no-pager -l

go version
docker version
```

> 메모: 위 과정을 이미 수행했다면 **다시 실행할 필요 없음**. Docker 그룹 반영(`newgrp docker`)은 **현재 셸에만** 적용됩니다.

---

## 5. 빌드 & 이미지 준비

```bash
# 바이너리 빌드(로컬 테스트용)
go build -o bin/k8s-privileged-monitor ./cmd/agent

# 컨테이너 이미지 빌드
docker build -t k8s-privileged-monitor:0.1 .

# (containerd로 옮기기) - kubelet이 바로 쓰도록 import
docker save k8s-privileged-monitor:0.1 -o /tmp/monitor.tar
sudo ctr -n k8s.io images import /tmp/monitor.tar

# 확인
sudo ctr -n k8s.io images ls | grep k8s-privileged-monitor

# (선택) 오래된 태그 삭제
# sudo ctr -n k8s.io images rm docker.io/library/k8s-privileged-monitor:0.2
```

---

## 6. 배포

```bash
# RBAC/DaemonSet/Service 적용
kubectl apply -f k8s/monitor.yaml

# 에이전트 상태 확인
kubectl -n kube-system get pods -l app=k8s-privileged-monitor -o wide

# 포트포워딩(테스트용, 새 터미널 권장)
kubectl -n kube-system port-forward ds/k8s-privileged-monitor 18080:8080

# 헬스체크
curl -i http://localhost:18080/healthz
```

---

## 7. 샘플 워크로드(옵션)

```bash
# Nginx Deployment (replicas=2)
kubectl create deployment demo --image=nginx --replicas=2 -n default
kubectl -n default rollout status deploy/demo
kubectl -n default expose deploy demo --port=80 --target-port=80

# 지속 트래픽(loadgen) - demo로 HTTP 요청 반복
kubectl -n default run loadgen --image=busybox:1.36 --restart=Never -- \
  sh -c 'while true; do wget -q -O- http://demo.default.svc.cluster.local/ >/dev/null; done'

# CPU 부하(cpu-burn) - yes로 CPU 지속 사용
kubectl -n default run cpu-burn --image=busybox:1.36 --restart=Never -- \
  sh -c 'yes > /dev/null'
```

정리:
```bash
kubectl -n default delete svc demo --ignore-not-found
kubectl -n default delete deploy demo --ignore-not-found
kubectl -n default delete pod loadgen cpu-burn --ignore-not-found
```

---

## 8. API 레퍼런스

> **시계열 공통 규칙**: `?window=<초>` 지원하는 엔드포인트는 반환 배열이 **최신 → 과거** 순으로 정렬됩니다.  
> 즉 `.[0] = 최신`, `.[-1] = 윈도우 시작 시점 근처`.

### 8.1 Nodes
- `GET /api/nodes` → 현재 에이전트 노드의 **최신 스냅샷 목록(1건)**  
- `GET /api/nodes/<node>` → 특정 노드 **최신(기본)/시계열(?window)**  
- `GET /api/nodes/<node>/pods` → 해당 노드에 스케줄된 **포드들의 최신 스냅샷 목록**

예시:
```bash
curl -s http://localhost:18080/api/nodes | jq .
curl -s "http://localhost:18080/api/nodes/$(hostname)" | jq .
curl -s "http://localhost:18080/api/nodes?window=10" | jq '.[0], .[-1]'
curl -s "http://localhost:18080/api/nodes/$(hostname)?window=10" | jq '.[0], .[-1]'
curl -s "http://localhost:18080/api/nodes/$(hostname)/pods" | jq .
```

### 8.2 Pods
- `GET /api/pods` → **해당 노드**의 모든 포드 최신 스냅샷
- `GET /api/pods/<ns>/<pod>` → 특정 포드 **최신/시계열(?window)**  
- *(호환 라우트, 환경에 따라 활성)* `GET /api/pods/<pod>` → 이름만으로 단건 조회(동명 다수 시 충돌)

예시:
```bash
curl -s http://localhost:18080/api/pods | jq .
curl -s "http://localhost:18080/api/pods/default/$(kubectl -n default get pod -o jsonpath='{.items[0].metadata.name}')" | jq .
curl -s "http://localhost:18080/api/pods/default/$(kubectl -n default get pod -o jsonpath='{.items[0].metadata.name}')?window=10" | jq '.[0], .[-1]'
curl -s "http://localhost:18080/api/pods/$(kubectl get pods -A -o jsonpath='{.items[0].metadata.name}')" | jq .
```

### 8.3 Namespaces
- `GET /api/namespaces` → **노드 로컬** 네임스페이스 **합산 최신/시계열(?window)**  
- `GET /api/namespaces/<ns>` → 해당 네임스페이스 **합산 최신/시계열(?window)**  
- `GET /api/namespaces/<ns>/pods` → 네임스페이스 내 포드 **최신 스냅샷 목록**

예시:
```bash
curl -s http://localhost:18080/api/namespaces | jq .
curl -s http://localhost:18080/api/namespaces/default | jq .
curl -s http://localhost:18080/api/namespaces/default/pods | jq .
curl -s "http://localhost:18080/api/namespaces?window=10" | jq '.[0], .[-1]'
curl -s "http://localhost:18080/api/namespaces/default?window=10" | jq '.[0], .[-1]'
```

### 8.4 Deployments
- `GET /api/namespaces/<ns>/deployments` → 디플로이먼트 **이름 목록**
- `GET /api/namespaces/<ns>/deployments/<dp>` → 해당 디플로이먼트 **합산 최신**
- `GET /api/namespaces/<ns>/deployments/<dp>/pods` → 디플로이먼트 소속 포드 **최신 스냅샷 목록**

예시:
```bash
curl -s http://localhost:18080/api/namespaces/default/deployments | jq .
curl -s http://localhost:18080/api/namespaces/default/deployments/demo | jq .
curl -s http://localhost:18080/api/namespaces/default/deployments/demo/pods | jq .
```

---

## 9. 내부 동작 개요

- **indexer**: client-go informer로 Pod/ReplicaSet/Deployment 캐시 & 오너 추적  
- **sampler**: 1초마다
  - 노드 전체 지표 수집
  - 노드에 스케줄된 각 **Pod**의 cgroup/네트워크 지표 수집
  - `Store.Add(Key, Metrics)`로 ring buffer에 적재
- **agg.Store**: key별 **고정 크기 ring buffer(300)** 보관, `since`로 윈도우 슬라이스
- **api**:  
  - `latestOf`(최근 5초 내 샘플) 또는 `Store.Window`로 질의  
  - 네임스페이스/디플로이먼트는 **해당 노드에 존재하는 포드 합산**(클러스터 전역 아님)

---

## 10. 보안/운영 고려사항

- **privileged** + `hostPID` + `hostNetwork` 사용 → **운영 클러스터에 투입 시 주의**  
  - 실험/내부 환경 권장, 필요 시 전용 노드/네임스페이스/네트워크 정책 적용
- `/sys`는 **readOnly** 마운트
- RBAC은 **read/list/watch** 권한만 사용
- 리소스 사용을 제한하고 싶다면 DaemonSet 컨테이너에 **requests/limits**를 추가

---

## 11. 트러블슈팅

- 이미지 못 찾음
  - `docker save` → `sudo ctr -n k8s.io images import` 다시 수행
  - 현재 태그 확인: `sudo ctr -n k8s.io images ls | grep k8s-privileged-monitor`
- 오래된 태그 제거  
  - `sudo ctr -n k8s.io images rm docker.io/library/k8s-privileged-monitor:<태그>`
- 에이전트 로그
  - `kubectl -n kube-system logs ds/k8s-privileged-monitor -c agent`
- cgroup 버전 확인
  - v2 파일 존재 여부: `/sys/fs/cgroup/cgroup.controllers`
- 값이 0
  - 정적/호스트네트워크 파드는 0이 나올 수 있음(설계상)

---

## 12. 정리(삭제)

```bash
# 에이전트
kubectl delete -f k8s/monitor.yaml

# 샘플 워크로드
kubectl -n default delete svc demo --ignore-not-found
kubectl -n default delete deploy demo --ignore-not-found
kubectl -n default delete pod loadgen cpu-burn --ignore-not-found
```
