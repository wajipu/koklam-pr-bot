#!/usr/bin/env bash
# KoKLam PR Bot — 本机中枢生产（Release）部署脚本（koklam-plus@release → koklam_release）
# 安全护栏：
#   1. 仅允许人工显式确认触发，严禁由 PR 合并自动调用；
#   2. 硬锁定 origin/release 分支与生产主机（拒绝 Beta 主机）；支持校验 KOKLAM_RELEASE_EXPECTED_SHA 防竞态；
#   3. 远端切流前默认执行 backup-postgres.sh + 备份 compose.api.yaml + 校验 docker compose config；
#   4. 切流后执行健康检查（http://127.0.0.1:18081/ 返回 200 且目标容器稳定 running），异常立即自动回滚到上一版镜像。
set -euo pipefail

REPO_DIR="${KOKLAM_REPO_DIR:-/Users/wajipu/Documents/project/koklam-plus}"
RELEASE_HOST="${KOKLAM_RELEASE_HOST:-koklam_release}"
SERVICES_RAW="${KOKLAM_RELEASE_SERVICES:-api,realtime,edge-rpc}"
BACKUP_DB="${KOKLAM_RELEASE_BACKUP_DB:-1}"
EXPECTED_SHA="${KOKLAM_RELEASE_EXPECTED_SHA:-}"
PROD_DIR="/opt/koklam/app/production"
TMP_WT="/tmp/koklam-release-build-$$"
REMOTE_STAGE=""

if [[ -z "$RELEASE_HOST" || "$RELEASE_HOST" == "koklam" || "$RELEASE_HOST" == *"beta"* ]]; then
  echo "ERROR: 非法生产主机配置：$RELEASE_HOST（禁止指向 Beta）" >&2
  exit 1
fi

# 解析待发布服务列表（白名单：api / realtime / edge-rpc）
DEPLOY_API=0
DEPLOY_REALTIME=0
DEPLOY_EDGE=0
IFS=',' read -ra _SVCS <<< "$SERVICES_RAW"
for s in "${_SVCS[@]}"; do
  s="$(echo "$s" | tr -d '[:space:]')"
  case "$s" in
    api) DEPLOY_API=1 ;;
    realtime) DEPLOY_REALTIME=1 ;;
    edge-rpc) DEPLOY_EDGE=1 ;;
    "") ;;
    *) echo "ERROR: 不支持的生产服务名: $s（仅允许 api,realtime,edge-rpc）" >&2; exit 1 ;;
  esac
done
if [[ "$DEPLOY_API" -eq 0 && "$DEPLOY_REALTIME" -eq 0 && "$DEPLOY_EDGE" -eq 0 ]]; then
  echo "ERROR: 未选择任何要发布的生产服务" >&2
  exit 1
fi

# 本地单飞锁，避免重叠发布
exec 8<"$0"
python3 -c 'import fcntl; fcntl.flock(8, fcntl.LOCK_EX | fcntl.LOCK_NB)' || { echo "已有生产发布正在运行" >&2; exit 1; }

cleanup() {
  if [[ "${REMOTE_STAGE:-}" =~ ^/opt/koklam/prod-release[.][[:alnum:]]{10}$ ]]; then
    ssh -o BatchMode=yes -o ConnectTimeout=5 "$RELEASE_HOST" \
      "if [ -d '$REMOTE_STAGE' ]; then (flock -n 7 && rm -rf -- '$REMOTE_STAGE') 7<'$REMOTE_STAGE'; fi" || true
  fi
  git -C "$REPO_DIR" worktree remove --force "$TMP_WT" >/dev/null 2>&1 || true
  rm -rf "$TMP_WT" >/dev/null 2>&1 || true
  git -C "$REPO_DIR" worktree prune >/dev/null 2>&1 || true
}
trap cleanup EXIT

# 1. 拉取最新 origin/release 到隔离临时 worktree 并校验预期提交
echo "[1/5] 拉取最新 origin/release..."
git -C "$REPO_DIR" fetch origin release --quiet
SHA_FULL="$(git -C "$REPO_DIR" rev-parse origin/release)"
SHA9="${SHA_FULL:0:9}"
if [[ -n "$EXPECTED_SHA" && "${SHA_FULL,,}" != "${EXPECTED_SHA,,}"* ]]; then
  echo "ERROR: origin/release 已变更为 ${SHA9}，与确认发布时的 ${EXPECTED_SHA} 不一致，已中止发布请重新预览确认" >&2
  exit 1
fi
git -C "$REPO_DIR" worktree add --detach "$TMP_WT" "$SHA_FULL" --quiet

REMOTE_ARCH="$(ssh -o ConnectTimeout=15 -o BatchMode=yes "$RELEASE_HOST" 'uname -m')"
case "$REMOTE_ARCH" in
  x86_64|amd64) GOARCH_TARGET="amd64" ;;
  aarch64|arm64) GOARCH_TARGET="arm64" ;;
  *) echo "ERROR: 不支持的生产服务器架构: $REMOTE_ARCH" >&2; exit 1 ;;
esac

# 2. 本机编译所选生产组件
echo "[2/5] 本机编译生产产物 ($SHA9 · services=${SERVICES_RAW})..."
if [[ -d "/opt/homebrew/Cellar/openjdk@17/17.0.15/libexec/openjdk.jdk/Contents/Home" ]]; then
  export JAVA_HOME="/opt/homebrew/Cellar/openjdk@17/17.0.15/libexec/openjdk.jdk/Contents/Home"
elif [[ -d "/opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home" ]]; then
  export JAVA_HOME="/opt/homebrew/opt/openjdk@17/libexec/openjdk.jdk/Contents/Home"
fi
export PATH="${JAVA_HOME:+$JAVA_HOME/bin:}/opt/homebrew/bin:/usr/local/bin:$PATH"

LAYERS_DIR="$TMP_WT/layers"
GO_OUT_DIR="$TMP_WT/go-out"
mkdir -p "$LAYERS_DIR" "$GO_OUT_DIR"

if [[ "$DEPLOY_API" -eq 1 ]]; then
  echo "  -> Maven 打包 ruoyi-admin 并拆出 Spring Boot 分层..."
  (cd "$TMP_WT" && mvn -B -ntp -T 1C -pl ruoyi-admin -am package -DskipTests -q)
  JAR_PATH="$(ls -1 "$TMP_WT"/ruoyi-admin/target/ruoyi-admin*.jar 2>/dev/null | grep -vE '(-sources|-javadoc|original-)' | head -n 1)"
  if [[ -z "$JAR_PATH" || ! -f "$JAR_PATH" ]]; then
    echo "ERROR: 未找到打包产物 ruoyi-admin*.jar" >&2
    exit 1
  fi
  java -Djarmode=tools -jar "$JAR_PATH" extract --layers --launcher --destination "$LAYERS_DIR" >/dev/null 2>&1
fi

if [[ "$DEPLOY_REALTIME" -eq 1 ]]; then
  if [[ ! -f "$TMP_WT/ruoyi-extend/ruoyi-realtime-gateway/go.mod" ]]; then
    echo "ERROR: release 分支缺少 ruoyi-extend/ruoyi-realtime-gateway/go.mod" >&2
    exit 1
  fi
  echo "  -> 交叉编译 Go realtime-gateway (linux/${GOARCH_TARGET})..."
  (cd "$TMP_WT/ruoyi-extend/ruoyi-realtime-gateway" && CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH_TARGET" \
    go build -trimpath -ldflags="-s -w" -o "$GO_OUT_DIR/realtime-gateway" ./cmd/realtime-gateway)
fi

if [[ "$DEPLOY_EDGE" -eq 1 ]]; then
  if [[ ! -f "$TMP_WT/ruoyi-extend/ruoyi-edge-gateway/go.mod" ]]; then
    echo "ERROR: release 分支缺少 ruoyi-extend/ruoyi-edge-gateway/go.mod" >&2
    exit 1
  fi
  echo "  -> 交叉编译 Go edge-rpc-gateway (linux/${GOARCH_TARGET})..."
  (cd "$TMP_WT/ruoyi-extend/ruoyi-edge-gateway" && CGO_ENABLED=0 GOOS=linux GOARCH="$GOARCH_TARGET" \
    go build -mod=readonly -trimpath -buildvcs=false -ldflags="-s -w" -o "$GO_OUT_DIR/edge-rpc-gateway" .)
fi

# 3. 增量同步产物到生产独占暂存目录
echo "[3/5] 增量同步构建产物到生产主机 (${RELEASE_HOST})..."
REMOTE_STAGE="$(ssh -o ConnectTimeout=15 -o BatchMode=yes "$RELEASE_HOST" 'mktemp -d /opt/koklam/prod-release.XXXXXXXXXX')"
[[ "$REMOTE_STAGE" =~ ^/opt/koklam/prod-release[.][[:alnum:]]{10}$ ]] || exit 1

if [[ "$DEPLOY_API" -eq 1 ]]; then
  ssh -o ConnectTimeout=15 -o BatchMode=yes "$RELEASE_HOST" \
    "mkdir -p '$REMOTE_STAGE/java' /opt/koklam/release-local-stage && cp -a --reflink=auto /opt/koklam/release-local-stage/. '$REMOTE_STAGE/java/' 2>/dev/null || true"
  rsync -az --checksum --delete "$LAYERS_DIR/" "${RELEASE_HOST}:${REMOTE_STAGE}/java/"
fi
if [[ "$DEPLOY_REALTIME" -eq 1 || "$DEPLOY_EDGE" -eq 1 ]]; then
  ssh -o ConnectTimeout=15 -o BatchMode=yes "$RELEASE_HOST" "mkdir -p '$REMOTE_STAGE/go'"
  rsync -az --checksum "$GO_OUT_DIR/" "${RELEASE_HOST}:${REMOTE_STAGE}/go/"
fi

# 4. 远端持锁执行：备份数据库与 compose -> 构建镜像 -> 校验 compose -> 原子切换 -> 健康检查（失败自动回滚）
echo "[4/5] 在 ${RELEASE_HOST} 构建镜像、备份配置并切换生产容器..."
ssh -o ConnectTimeout=15 -o BatchMode=yes "$RELEASE_HOST" bash -s -- \
  "$REMOTE_STAGE" "$PROD_DIR" "$SHA9" "$SHA_FULL" "$DEPLOY_API" "$DEPLOY_REALTIME" "$DEPLOY_EDGE" "$BACKUP_DB" <<'PROD_REMOTE_EOF'
set -euo pipefail
REMOTE_STAGE="$1"
PROD_DIR="$2"
SHA9="$3"
SHA_FULL="$4"
DEPLOY_API="$5"
DEPLOY_REALTIME="$6"
DEPLOY_EDGE="$7"
BACKUP_DB="$8"

[[ "$REMOTE_STAGE" =~ ^/opt/koklam/prod-release[.][[:alnum:]]{10}$ ]] || exit 1
exec 7<"$REMOTE_STAGE"
flock -n 7 || exit 1
exec 9>/run/lock/koklam-prod-release.lock
flock -n 9 || { echo "ERROR: 生产主机上已有发布正在运行" >&2; exit 1; }

release_log=/opt/koklam/prod-last-release.log
install -m 600 /dev/null "$release_log"
exec 6>&1
exec >"$release_log" 2>&1
finish_prod_release() {
  local rc=$?
  trap - EXIT
  trap '' HUP INT TERM PIPE
  rm -rf -- "$REMOTE_STAGE" || true
  timeout 15s cat "$release_log" >&6 2>/dev/null || true
  exit "$rc"
}
trap finish_prod_release EXIT
trap 'exit 1' HUP INT TERM

echo "Production Release: $SHA_FULL (api=$DEPLOY_API realtime=$DEPLOY_REALTIME edge-rpc=$DEPLOY_EDGE backup_db=$BACKUP_DB)"

# 4.1 发布前数据库逻辑备份
if [[ "$BACKUP_DB" == "1" && -x "$PROD_DIR/scripts/backup-postgres.sh" ]]; then
  echo "  -> 执行发布前 PostgreSQL 备份 ($PROD_DIR/scripts/backup-postgres.sh)..."
  "$PROD_DIR/scripts/backup-postgres.sh"
fi

API_IMAGE="koklam/ruoyi-server:release-${SHA9}"
RT_IMAGE="koklam/realtime-gateway:release-${SHA9}"
EDGE_IMAGE="koklam/edge-rpc-gateway:release-${SHA9}"

# 4.2 构建所选服务镜像
if [[ "$DEPLOY_API" == "1" ]]; then
  rsync -a --checksum --delete "$REMOTE_STAGE/java/" /opt/koklam/release-local-stage/
  cat > "$REMOTE_STAGE/java/Dockerfile.layered" <<'DOCKER_API_EOF'
FROM dragonwell-registry.cn-hangzhou.cr.aliyuncs.com/dragonwell/dragonwell:17-anolis

LABEL maintainer="JiPu"

RUN mkdir -p /ruoyi/server/logs \
    /ruoyi/server/temp \
    /ruoyi/skywalking/agent

WORKDIR /ruoyi/server

ENV SERVER_PORT=8080 LANG=C.UTF-8 LC_ALL=C.UTF-8 JAVA_OPTS=""

EXPOSE ${SERVER_PORT}

COPY dependencies/ ./
COPY spring-boot-loader/ ./
COPY snapshot-dependencies/ ./
COPY application/ ./

SHELL ["/bin/bash", "-c"]

ENTRYPOINT java -Djava.security.egd=file:/dev/./urandom -Dserver.port=${SERVER_PORT} \
           -XX:+HeapDumpOnOutOfMemoryError -XX:+UseG1GC ${JAVA_OPTS} \
           org.springframework.boot.loader.launch.JarLauncher
DOCKER_API_EOF
  echo "  -> 构建生产镜像 $API_IMAGE..."
  docker build -q -f "$REMOTE_STAGE/java/Dockerfile.layered" -t "$API_IMAGE" "$REMOTE_STAGE/java"
fi

prepare_scratch_assets() {
  local dir="$1"
  mkdir -p "$dir/etc/ssl/certs" "$dir/usr/share/zoneinfo"
  cp /etc/ssl/certs/ca-certificates.crt "$dir/etc/ssl/certs/ca-certificates.crt" 2>/dev/null || \
    cp /etc/pki/tls/certs/ca-bundle.crt "$dir/etc/ssl/certs/ca-certificates.crt" 2>/dev/null || true
  cp -r /usr/share/zoneinfo/Asia "$dir/usr/share/zoneinfo/" 2>/dev/null || true
}

if [[ "$DEPLOY_REALTIME" == "1" ]]; then
  mkdir -p "$REMOTE_STAGE/rt-build"
  cp "$REMOTE_STAGE/go/realtime-gateway" "$REMOTE_STAGE/rt-build/realtime-gateway"
  chmod 755 "$REMOTE_STAGE/rt-build/realtime-gateway"
  prepare_scratch_assets "$REMOTE_STAGE/rt-build"
  cat > "$REMOTE_STAGE/rt-build/Dockerfile" <<'DOCKER_RT_EOF'
FROM scratch
COPY etc/ssl/certs/ /etc/ssl/certs/
COPY usr/share/zoneinfo/ /usr/share/zoneinfo/
COPY realtime-gateway /realtime-gateway
ENV TZ=Asia/Shanghai LANG=C.UTF-8 LC_ALL=C.UTF-8
ENTRYPOINT ["/realtime-gateway"]
DOCKER_RT_EOF
  echo "  -> 构建生产镜像 $RT_IMAGE..."
  docker build -q -t "$RT_IMAGE" "$REMOTE_STAGE/rt-build"
fi

if [[ "$DEPLOY_EDGE" == "1" ]]; then
  mkdir -p "$REMOTE_STAGE/edge-build"
  cp "$REMOTE_STAGE/go/edge-rpc-gateway" "$REMOTE_STAGE/edge-build/edge-rpc-gateway"
  chmod 755 "$REMOTE_STAGE/edge-build/edge-rpc-gateway"
  prepare_scratch_assets "$REMOTE_STAGE/edge-build"
  cat > "$REMOTE_STAGE/edge-build/Dockerfile" <<'DOCKER_EDGE_EOF'
FROM scratch
COPY etc/ssl/certs/ /etc/ssl/certs/
COPY usr/share/zoneinfo/ /usr/share/zoneinfo/
COPY edge-rpc-gateway /edge-rpc-gateway
ENV TZ=Asia/Shanghai LANG=C.UTF-8 LC_ALL=C.UTF-8
ENTRYPOINT ["/edge-rpc-gateway"]
DOCKER_EDGE_EOF
  echo "  -> 构建生产镜像 $EDGE_IMAGE..."
  docker build -q -t "$EDGE_IMAGE" "$REMOTE_STAGE/edge-build"
fi

# 4.3 备份 compose.api.yaml 并只更新所选服务的 image 行
cd "$PROD_DIR"
TS="$(date +%Y%m%d%H%M%S)"
BACKUP_COMPOSE="compose.api.yaml.bak.${TS}"
cp -p compose.api.yaml "$BACKUP_COMPOSE"

UPDATES=""
TARGET_SERVICES=()
if [[ "$DEPLOY_API" == "1" ]]; then
  UPDATES="${UPDATES}api=${API_IMAGE};"
  TARGET_SERVICES+=("api")
fi
if [[ "$DEPLOY_REALTIME" == "1" ]]; then
  UPDATES="${UPDATES}realtime=${RT_IMAGE};"
  TARGET_SERVICES+=("realtime")
fi
if [[ "$DEPLOY_EDGE" == "1" ]]; then
  UPDATES="${UPDATES}edge-rpc=${EDGE_IMAGE};"
  TARGET_SERVICES+=("edge-rpc")
fi

python3 - "$PROD_DIR/compose.api.yaml" "$UPDATES" <<'PY_SWAP'
import re, sys

compose_path = sys.argv[1]
raw_updates = sys.argv[2]
updates = {}
for item in raw_updates.split(";"):
    if "=" in item:
        k, v = item.split("=", 1)
        updates[k.strip()] = v.strip()

with open(compose_path, "r", encoding="utf-8") as f:
    lines = f.readlines()

current_svc = None
replaced = set()
out = []
for line in lines:
    m_svc = re.match(r"^  ([A-Za-z0-9_-]+):\s*$", line)
    if m_svc:
        current_svc = m_svc.group(1)
        out.append(line)
        continue
    if re.match(r"^[A-Za-z0-9_-]+:", line):
        current_svc = None
        out.append(line)
        continue
    if current_svc in updates and re.match(r"^    image:\s*\S+", line):
        out.append(f"    image: {updates[current_svc]}\n")
        replaced.add(current_svc)
        continue
    out.append(line)

missing = set(updates.keys()) - replaced
if missing:
    raise SystemExit(f"compose.api.yaml 中未找到待替换镜像字段的服务: {sorted(missing)}")

with open(compose_path, "w", encoding="utf-8") as f:
    f.writelines(out)
PY_SWAP

if ! docker compose -f compose.yaml -f compose.api.yaml config -q; then
  echo "ERROR: compose.api.yaml 校验失败，已恢复备份" >&2
  cp -p "$BACKUP_COMPOSE" compose.api.yaml
  exit 1
fi

rollback_now() {
  echo "⚠️ 触发自动回滚：恢复 $BACKUP_COMPOSE 并重启 ${TARGET_SERVICES[*]}..." >&2
  cp -p "$BACKUP_COMPOSE" compose.api.yaml
  docker compose -f compose.yaml -f compose.api.yaml up -d --no-deps "${TARGET_SERVICES[@]}" >&2 || true
}

echo "  -> 切换容器: ${TARGET_SERVICES[*]}..."
if ! docker compose -f compose.yaml -f compose.api.yaml up -d --no-deps "${TARGET_SERVICES[@]}"; then
  rollback_now
  exit 1
fi

# 5. 健康检查（失败自动回滚）
echo "[5/5] 生产健康检查与稳定性验收..."
if [[ "$DEPLOY_API" == "1" ]]; then
  OK_API=0
  for i in $(seq 1 45); do
    CODE="$(curl -sS -m 4 -o /dev/null -w '%{http_code}' http://127.0.0.1:18081/ 2>/dev/null || echo 000)"
    RUNNING="$(docker inspect --format '{{.State.Running}}' koklam-production-api-1 2>/dev/null || echo false)"
    if [[ "$CODE" == "200" && "$RUNNING" == "true" ]]; then
      OK_API=1
      break
    fi
    sleep 2
  done
  if [[ "$OK_API" != "1" ]]; then
    echo "ERROR: koklam-production-api-1 健康检查超时失败（最后状态码=${CODE:-000}），打印容器尾部日志：" >&2
    docker logs --tail 40 koklam-production-api-1 >&2 || true
    rollback_now
    exit 1
  fi
fi

if [[ "$DEPLOY_REALTIME" == "1" || "$DEPLOY_EDGE" == "1" ]]; then
  sleep 4
  if [[ "$DEPLOY_REALTIME" == "1" ]]; then
    ST="$(docker inspect --format '{{.State.Status}}' koklam-production-realtime-1 2>/dev/null || echo missing)"
    if [[ "$ST" != "running" ]]; then
      echo "ERROR: koklam-production-realtime-1 状态异常: $ST" >&2
      docker logs --tail 30 koklam-production-realtime-1 >&2 || true
      rollback_now
      exit 1
    fi
  fi
  if [[ "$DEPLOY_EDGE" == "1" ]]; then
    ST="$(docker inspect --format '{{.State.Status}}' koklam-production-edge-rpc-1 2>/dev/null || echo missing)"
    if [[ "$ST" != "running" ]]; then
      echo "ERROR: koklam-production-edge-rpc-1 状态异常: $ST" >&2
      docker logs --tail 30 koklam-production-edge-rpc-1 >&2 || true
      rollback_now
      exit 1
    fi
  fi
fi

echo "✅ 生产发布验收通过 ($SHA9)：已切换 ${TARGET_SERVICES[*]}，备份文件 $BACKUP_COMPOSE"
PROD_REMOTE_EOF
