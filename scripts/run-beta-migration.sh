#!/usr/bin/env bash
# KoKLam PR Bot — Beta 数据库迁移与只读审计插件脚本
# 安全硬边界：物理上仅允许连接 Beta 容器的 koklam_beta 数据库（koklam_migrator），绝不接触生产库！
#
# 传入环境变量：
#   MIGRATION_FILES  — 换行分隔的迁移 SQL 绝对路径列表（可为空，如仅跑纯审计检查）
#   AUDIT_FILES      — 换行分隔的只读审计 SQL 绝对路径列表
#   PR_REPO          — 仓库名（仅用于日志）
#   PR_NUMBER        — PR 编号（仅用于日志）
#   HEAD_SHA         — 提交 SHA（仅用于日志）
#   KOKLAM_BETA_HOST — Beta SSH Host（默认 koklam）
#   DRY_RUN          — 设为 1 时仅检查连通性与清单，不执行写入
set -euo pipefail

BETA_HOST="${KOKLAM_BETA_HOST:-koklam}"
PG_CONTAINER="koklam-infrastructure-postgres-1"
PG_USER="koklam_migrator"
PG_DB="koklam_beta"

# 物理防误连生产库保险丝
if [[ "$PG_DB" != "koklam_beta" ]]; then
  echo "FATAL: 拒绝连接非 Beta 数据库 ($PG_DB)" >&2
  exit 2
fi

START_TS=$(date +%s)
echo "🗄️ [Beta DB Plugin] 目标: ${BETA_HOST}/${PG_CONTAINER} (${PG_USER}@${PG_DB}) · ${PR_REPO:-repo}#${PR_NUMBER:-?} (${HEAD_SHA:-?})"

# 1. 校验 Beta Postgres 连通性
DB_PING="$(ssh -o BatchMode=yes -o ConnectTimeout=10 "$BETA_HOST" \
  "docker exec ${PG_CONTAINER} psql -U ${PG_USER} -d ${PG_DB} -v ON_ERROR_STOP=1 -Atc \"SELECT current_user || '@' || current_database();\"" 2>&1)" || {
  echo "ERROR: Beta Postgres 连通性校验失败: $DB_PING" >&2
  exit 1
}
echo "[1/4] Beta Postgres 连通正常: $DB_PING"

# 解析文件列表（按文件名排序）
MIG_LIST=()
if [[ -n "${MIGRATION_FILES:-}" ]]; then
  while IFS= read -r line; do
    [[ -n "$line" ]] && MIG_LIST+=("$line")
  done < <(printf '%s\n' "$MIGRATION_FILES" | sed '/^$/d' | sort)
fi

AUD_LIST=()
if [[ -n "${AUDIT_FILES:-}" ]]; then
  while IFS= read -r line; do
    [[ -n "$line" ]] && AUD_LIST+=("$line")
  done < <(printf '%s\n' "$AUDIT_FILES" | sed '/^$/d' | sort)
fi

echo "[2/4] 待执行迁移 ${#MIG_LIST[@]} 个，待执行只读审计 ${#AUD_LIST[@]} 个"

if [[ "${DRY_RUN:-0}" == "1" ]]; then
  for f in "${MIG_LIST[@]}"; do echo "  [DRY_RUN MIG] $(basename "$f")"; done
  for f in "${AUD_LIST[@]}"; do echo "  [DRY_RUN AUD] $(basename "$f")"; done
  echo "✅ DRY_RUN 检查通过"
  exit 0
fi

# 2. 执行迁移脚本（每个脚本执行 2 遍，验证事务与严格幂等性）
if [[ ${#MIG_LIST[@]} -gt 0 ]]; then
  echo "[3/4] 开始执行迁移脚本（每个脚本执行 2 遍验证幂等）..."
  for f in "${MIG_LIST[@]}"; do
    if [[ ! -f "$f" ]]; then
      echo "ERROR: 找不到迁移文件: $f" >&2
      exit 1
    fi
    base="$(basename "$f")"
    echo "  ▶ [第1遍] $base"
    { printf 'SET ROLE koklam_owner;\n'; cat "$f"; } | ssh -o BatchMode=yes -o ConnectTimeout=10 "$BETA_HOST" \
      "docker exec -i -e PGOPTIONS='-c client_min_messages=warning' ${PG_CONTAINER} psql -U ${PG_USER} -d ${PG_DB} -v ON_ERROR_STOP=1 -q" || {
      echo "ERROR: 迁移脚本第 1 遍执行失败: $base" >&2
      exit 1
    }
    echo "  ▶ [第2遍·幂等校验] $base"
    { printf 'SET ROLE koklam_owner;\n'; cat "$f"; } | ssh -o BatchMode=yes -o ConnectTimeout=10 "$BETA_HOST" \
      "docker exec -i -e PGOPTIONS='-c client_min_messages=warning' ${PG_CONTAINER} psql -U ${PG_USER} -d ${PG_DB} -v ON_ERROR_STOP=1 -q" || {
      echo "ERROR: 迁移脚本第 2 遍幂等重跑失败（请补齐 IF NOT EXISTS / ON CONFLICT）: $base" >&2
      exit 1
    }
  done
else
  echo "[3/4] 无独立 migrations/*.sql，跳过迁移写入"
fi

# 3. 执行只读审计脚本（强制开启 default_transaction_read_only=on 双重保险）
if [[ ${#AUD_LIST[@]} -gt 0 ]]; then
  echo "[4/4] 开始执行只读审计脚本..."
  for f in "${AUD_LIST[@]}"; do
    if [[ ! -f "$f" ]]; then
      echo "ERROR: 找不到审计文件: $f" >&2
      exit 1
    fi
    base="$(basename "$f")"
    echo "  🔍 [只读审计] $base"
    { printf 'SET ROLE koklam_owner;\n'; cat "$f"; } | ssh -o BatchMode=yes -o ConnectTimeout=10 "$BETA_HOST" \
      "docker exec -i -e PGOPTIONS='-c default_transaction_read_only=on -c client_min_messages=warning' ${PG_CONTAINER} psql -U ${PG_USER} -d ${PG_DB} -v ON_ERROR_STOP=1 -q" || {
      echo "ERROR: 只读审计脚本校验未通过: $base" >&2
      exit 1
    }
  done
else
  echo "[4/4] 无审计脚本"
fi

ELAPSED=$(( $(date +%s) - START_TS ))
echo "✅ Beta 迁移与只读审计全部通过（迁移 ${#MIG_LIST[@]} 个 ×2 幂等，审计 ${#AUD_LIST[@]} 个，耗时 ${ELAPSED}s）"
