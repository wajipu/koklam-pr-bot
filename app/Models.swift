import Foundation

// MARK: - Models

struct TokenUsage: Codable, Equatable, Sendable {
    let input_tokens: Int64
    let cached_tokens: Int64
    let output_tokens: Int64
    let total_tokens: Int64

    var netTokens: Int64 {
        let uncached = max(0, input_tokens - cached_tokens)
        return uncached + output_tokens
    }
}

struct DecisionItem: Codable, Identifiable, Equatable, Sendable {
    let id: String
    let created_at: String
    let repo: String
    let short_repo: String?
    let number: Int
    let title: String
    let url: String
    let sha8: String
    let reason: String
    let question: String
    let context: String
    let agent_session: String?

    var displayRepo: String {
        if let s = short_repo, !s.isEmpty { return s }
        return String(repo.split(separator: "/").last ?? Substring(repo))
    }

    func fixPrompt(note: String = "") -> String {
        let body = context.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? question : context
        var lines: [String] = [
            "请处理 PR \(repo)#\(number)（\(title)）的问题，修复并跑通必要校验后推送新提交，由 koklam-pr-bot 自动复审并合并：",
            "PR 链接：\(url)（当前提交：\(sha8)）",
        ]
        let extra = note.trimmingCharacters(in: .whitespacesAndNewlines)
        if !extra.isEmpty {
            lines.append("补充决定：\(extra)")
        }
        lines.append("")
        lines.append(body)
        return lines.joined(separator: "\n")
    }
}

struct ResolvedDecision: Codable, Identifiable, Equatable, Sendable {
    let id: String
    let resolved_at: String
    let repo: String
    let short_repo: String?
    let number: Int
    let title: String
    let url: String
    let question: String
    let reply_text: String
    let action: String
    let result_note: String

    var displayRepo: String {
        if let s = short_repo, !s.isEmpty { return s }
        return String(repo.split(separator: "/").last ?? Substring(repo))
    }
}

struct ChatMessageItem: Codable, Identifiable, Equatable, Sendable {
    let id: String
    let role: String
    let at: String
    let text: String
    let badge: String?
}

struct TimelineEventItem: Codable, Identifiable, Equatable, Sendable {
    let id: String
    let at: String
    let kind: String
    let actor: String?
    let pill: String?
    let summary: String
    let detail: String?
    let repo: String?
    let number: Int?
    let url: String?
}

struct BetaServiceStatus: Codable, Identifiable, Equatable, Sendable {
    var id: String { name }
    let name: String
    let label: String
    let image: String
    let status: String
    let healthy: Bool
}

struct BetaHealthSnapshot: Codable, Equatable, Sendable {
    let checked_at: String
    let reachable: Bool
    let all_healthy: Bool
    let current_image: String
    let services: [BetaServiceStatus]
    let rollback_images: [String]?
    let error: String?
}

struct SSHHostCandidate: Codable, Equatable, Identifiable, Sendable {
    var id: String { alias }
    let alias: String
    let host_name: String?
    let user: String?
}

struct ServerContainerConfig: Codable, Equatable, Identifiable, Sendable {
    var id: String { name }
    var name: String
    var label: String
}

struct ServerTargetConfig: Codable, Equatable, Identifiable, Sendable {
    var id: String
    var name: String
    var ssh_host: String
    var primary_container: String?
    var rollback_image_repo: String?
    var rollback_tag_prefix: String?
    var allow_rollback: Bool?
    var containers: [ServerContainerConfig]
}

struct ServerHealthSnapshot: Codable, Equatable, Identifiable, Sendable {
    let id: String
    let name: String
    let ssh_host: String
    let primary_container: String?
    let allow_rollback: Bool?
    let checked_at: String
    let reachable: Bool
    let all_healthy: Bool
    let current_image: String
    let services: [BetaServiceStatus]
    let rollback_images: [String]?
    let error: String?
}

struct DailyDigestResponse: Codable, Sendable {
    let ok: Bool
    let day: String
    let review_count: Int
    let pr_count: Int
    let merged_count: Int
    let markdown: String
}

struct BotSnapshot: Codable, Equatable, Sendable {
    let status: String
    let paused: Bool
    let concurrency: Int
    let last_scan_at: String?
    let next_scan_in_sec: Int?
    let repos: [String]
    let active_tasks: [ActiveTask]
    let pending_queue: [QueuedTask]
    let open_prs: [OpenPR]
    let history: [HistoryItem]
    let logs: [String]
    let today_usage: TokenUsage?
    let total_usage: TokenUsage?
    let pending_decisions: [DecisionItem]?
    let resolved_decisions: [ResolvedDecision]?
    let chat_messages: [ChatMessageItem]?
    let timeline_events: [TimelineEventItem]?
    let codeup_sync_pending_sec: Int?
    let beta_health: BetaHealthSnapshot?
    let servers_health: [ServerHealthSnapshot]?
}

struct PipelineStep: Codable, Equatable, Sendable {
    let name: String
    let status: String // done | running | failed | skipped
    let detail: String
    let duration_sec: Int
    let at: String
}

struct ActiveTask: Codable, Identifiable, Equatable, Sendable {
    let id: String
    let worker_id: Int
    let repo: String
    let short_repo: String?
    let number: Int
    let title: String
    let url: String
    let sha8: String
    let source_kind: String?
    let trigger_info: String
    let stage: String
    let elapsed_sec: Int
    let live_lines: [String]?
    let steps: [PipelineStep]?

    var safeLiveLines: [String] { live_lines ?? [] }
    var displayRepo: String {
        if let s = short_repo, !s.isEmpty { return s }
        return String(repo.split(separator: "/").last ?? Substring(repo))
    }
}

struct QueuedTask: Codable, Identifiable, Equatable, Sendable {
    let id: String
    let repo: String
    let short_repo: String?
    let number: Int
    let title: String
    let url: String
    let sha8: String
    let trigger_info: String

    var displayRepo: String {
        if let s = short_repo, !s.isEmpty { return s }
        return String(repo.split(separator: "/").last ?? Substring(repo))
    }
}

struct OpenPR: Codable, Identifiable, Equatable, Sendable {
    let id: String
    let repo: String
    let short_repo: String?
    let number: Int
    let title: String
    let url: String
    let head: String
    let base: String
    let sha8: String
    let is_draft: Bool
    let reviewed: Bool
    let agent_session: String?

    var displayRepo: String {
        if let s = short_repo, !s.isEmpty { return s }
        return String(repo.split(separator: "/").last ?? Substring(repo))
    }
}

struct HistoryItem: Codable, Identifiable, Equatable, Sendable {
    let id: String
    let finished_at: String
    let duration_sec: Int
    let ok: Bool
    let verdict: String?
    let outcome: String?
    let source_kind: String?
    let fixer_agent: String?
    let merged: Bool?
    let merge_note: String?
    let fix_dispatched: Bool?
    let fix_note: String?
    let test_checklist: [String]?
    let steps: [PipelineStep]?
    let usage: TokenUsage?
    let repo: String
    let short_repo: String?
    let number: Int
    let title: String
    let url: String
    let sha8: String
    let trigger_info: String
    let summary: String
    let body: String

    var displayRepo: String {
        if let s = short_repo, !s.isEmpty { return s }
        return String(repo.split(separator: "/").last ?? Substring(repo))
    }
}

struct GitHubRelease: Codable, Sendable {
    let tag_name: String
    let html_url: String
}

struct ReleaseCommitItem: Codable, Identifiable, Equatable, Sendable {
    let sha: String
    let subject: String
    let date: String
    var id: String { sha + subject }
}

struct ReleasePreview: Codable, Equatable, Sendable {
    let ok: Bool
    let error: String?
    let host: String
    let branch: String
    let target_sha: String
    let target_sha9: String
    let target_summary: String
    let current_api_image: String
    let current_realtime_image: String
    let current_edge_image: String
    let current_sha: String
    let already_up_to_date: Bool
    let commits: [ReleaseCommitItem]
    let sql_files: [String]
    let has_java_changes: Bool
    let has_realtime_changes: Bool
    let has_edge_changes: Bool
    let deploy_script_exists: Bool
    let deploy_running: Bool
}

struct BotConfigPayload: Codable, Equatable, Sendable {
    var repos: [String]
    var local_repo_map: [String: String]?
    var allowed_commenters: [String]?
    var auto_review: Bool
    var comment_trigger: Bool
    var auto_fix: Bool
    var auto_merge: Bool
    var fallback_new_session: Bool
    var live_status_comment: Bool?
    var skip_draft: Bool
    var github_app_id: String?
    var github_app_private_key: String?
    var fallback_fixer: String
    var max_fix_rounds: Int
    var review_agent: String?
    var review_model: String?
    var discovered_models: [String: [String]]?
    var reasoning_effort: String
    var poll_interval_seconds: Int
    var concurrency: Int
    var beta_deploy_mode: String?
    var beta_deploy_script: String?
    var beta_debounce_minutes: Int?
    var db_migration_mode: String?
    var db_migration_script: String?
    var servers: [ServerTargetConfig]?
    var ssh_hosts: [SSHHostCandidate]?
    var config_path: String?
}

enum PopoverTab: String, CaseIterable, Identifiable {
    case prs = "Open PR"
    case decisions = "待拍板"
    case running = "链路"
    case history = "历史"
    case logs = "日志"

    var id: String { rawValue }
}

