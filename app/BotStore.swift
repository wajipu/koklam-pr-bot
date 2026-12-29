import SwiftUI
import AppKit
import UserNotifications

// MARK: - Store

@MainActor
final class BotStore: ObservableObject {
    static let githubRepo = "wajipu/koklam-pr-bot"
    static let currentVersion: String =
        (Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String) ?? "1.0.0"

    @Published var connected = false
    @Published var status = "idle"
    @Published var paused = false
    @Published var concurrency = 3
    @Published var nextScanInSec: Int? = nil
    @Published var activeTasks: [ActiveTask] = []
    @Published var pendingQueue: [QueuedTask] = []
    @Published var openPRs: [OpenPR] = []
    @Published var history: [HistoryItem] = []
    @Published var logs: [String] = []
    @Published var todayUsage: TokenUsage?
    @Published var totalUsage: TokenUsage?
    @Published var pendingDecisions: [DecisionItem] = []
    @Published var resolvedDecisions: [ResolvedDecision] = []
    @Published var chatMessages: [ChatMessageItem] = []
    @Published var timelineEvents: [TimelineEventItem] = []
    @Published var codeupSyncPendingSec: Int = 0
    @Published var betaHealth: BetaHealthSnapshot?
    @Published var serversHealth: [ServerHealthSnapshot] = []
    @Published var toastMessage: String?
    @Published var lastError: String?

    // Update checker state
    @Published var latestVersion: String?
    @Published var latestReleaseURL: URL?
    @Published var checkingUpdate = false

    private let baseURL = URL(string: "http://127.0.0.1:18787")!
    private let localSession: URLSession
    private var pollTask: Task<Void, Never>?
    private var lastNotifiedHistoryID: String?
    private var initializedHistory = false
    private var consecutiveFailures = 0
    private var lastDaemonStartAttempt: Date = .distantPast
    @Published var startingDaemon = false

    init() {
        let cfg = URLSessionConfiguration.ephemeral
        // Explicitly disable all system/Clash proxies for 127.0.0.1 IPC
        cfg.connectionProxyDictionary = [
            "HTTPEnable": 0,
            "HTTPSEnable": 0,
            "SOCKSEnable": 0,
            "ProxyAutoConfigEnable": 0,
            "ProxyAutoDiscoveryEnable": 0
        ]
        cfg.timeoutIntervalForRequest = 8
        cfg.timeoutIntervalForResource = 10
        cfg.waitsForConnectivity = false
        self.localSession = URLSession(configuration: cfg)
        NotificationDelegate.shared.setup()
        startPolling()
        checkForUpdates(silent: true)
    }

    func startPolling() {
        pollTask?.cancel()
        let session = self.localSession
        let statusURL = self.baseURL.appendingPathComponent("api/status")

        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                let result: Result<BotSnapshot, Error> = await Task.detached(priority: .utility) {
                    do {
                        let (data, resp) = try await session.data(from: statusURL)
                        guard let http = resp as? HTTPURLResponse, http.statusCode == 200 else {
                            let code = (resp as? HTTPURLResponse)?.statusCode ?? -1
                            return .failure(NSError(domain: "HTTP", code: code, userInfo: [NSLocalizedDescriptionKey: "HTTP \(code)"]))
                        }
                        return .success(try JSONDecoder().decode(BotSnapshot.self, from: data))
                    } catch {
                        return .failure(error)
                    }
                }.value

                guard let self else { return }
                switch result {
                case .success(let d):
                    self.consecutiveFailures = 0
                    self.lastError = nil
                    self.apply(d)
                case .failure(let err):
                    self.consecutiveFailures += 1
                    self.lastError = err.localizedDescription
                    if self.consecutiveFailures >= 3 && self.connected {
                        self.connected = false
                    }
                    if !self.connected && (self.consecutiveFailures == 1 || self.consecutiveFailures % 5 == 0) {
                        self.ensureDaemonRunning(force: false)
                    }
                }

                let sleepNs: UInt64 = self.activeTasks.isEmpty ? 3_000_000_000 : 1_500_000_000
                try? await Task.sleep(nanoseconds: sleepNs)
            }
        }
    }

    func ensureDaemonRunning(force: Bool = false) {
        let now = Date()
        if !force && now.timeIntervalSince(lastDaemonStartAttempt) < 15 {
            return
        }
        lastDaemonStartAttempt = now
        startingDaemon = true

        Task.detached(priority: .userInitiated) {
            let home = FileManager.default.homeDirectoryForCurrentUser.path
            let uid = getuid()
            let plistPath = "\(home)/Library/LaunchAgents/com.wajipu.koklam-pr-bot.plist"

            var startedViaLaunchd = false
            if FileManager.default.fileExists(atPath: plistPath) {
                let p = Process()
                p.executableURL = URL(fileURLWithPath: "/bin/launchctl")
                p.arguments = ["bootstrap", "gui/\(uid)", plistPath]
                p.standardOutput = Pipe()
                p.standardError = Pipe()
                try? p.run()
                p.waitUntilExit()
                if p.terminationStatus == 0 {
                    startedViaLaunchd = true
                } else {
                    // Already bootstrapped — try kickstart
                    let k = Process()
                    k.executableURL = URL(fileURLWithPath: "/bin/launchctl")
                    k.arguments = ["kickstart", "gui/\(uid)/com.wajipu.koklam-pr-bot"]
                    k.standardOutput = Pipe()
                    k.standardError = Pipe()
                    try? k.run()
                    k.waitUntilExit()
                    startedViaLaunchd = (k.terminationStatus == 0)
                }
            }

            if !startedViaLaunchd {
                if let execURL = Bundle.main.executableURL {
                    let daemonURL = execURL.deletingLastPathComponent().appendingPathComponent("koklam-pr-botd")
                    if FileManager.default.isExecutableFile(atPath: daemonURL.path) {
                        let dataDir = "\(home)/.koklam-pr-bot"
                        try? FileManager.default.createDirectory(atPath: dataDir, withIntermediateDirectories: true)
                        let logPath = "\(dataDir)/bot.log"
                        if !FileManager.default.fileExists(atPath: logPath) {
                            FileManager.default.createFile(atPath: logPath, contents: nil)
                        }
                        let proc = Process()
                        proc.executableURL = daemonURL
                        var env = ProcessInfo.processInfo.environment
                        let extraPath = "\(home)/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin"
                        env["PATH"] = extraPath + ":" + (env["PATH"] ?? "")
                        env["HOME"] = home
                        proc.environment = env
                        if let fh = FileHandle(forWritingAtPath: logPath) {
                            fh.seekToEndOfFile()
                            proc.standardOutput = fh
                            proc.standardError = fh
                        }
                        try? proc.run()
                    }
                }
            }

            try? await Task.sleep(nanoseconds: 1_200_000_000)
            await MainActor.run { [weak self] in
                self?.startingDaemon = false
                self?.refreshNow()
            }
        }
    }

    private func apply(_ d: BotSnapshot) {
        if !connected { connected = true }
        if status != d.status { status = d.status }
        if paused != d.paused { paused = d.paused }
        if concurrency != d.concurrency { concurrency = d.concurrency }
        if nextScanInSec != d.next_scan_in_sec { nextScanInSec = d.next_scan_in_sec }
        if activeTasks != d.active_tasks { activeTasks = d.active_tasks }
        if pendingQueue != d.pending_queue { pendingQueue = d.pending_queue }
        if openPRs != d.open_prs { openPRs = d.open_prs }
        if history != d.history {
            if initializedHistory, let newest = d.history.first, newest.id != lastNotifiedHistoryID {
                notifyForHistory(newest)
            }
            lastNotifiedHistoryID = d.history.first?.id
            initializedHistory = true
            history = d.history
        } else if !initializedHistory {
            lastNotifiedHistoryID = d.history.first?.id
            initializedHistory = true
        }
        if logs != d.logs { logs = d.logs }
        if todayUsage != d.today_usage { todayUsage = d.today_usage }
        if totalUsage != d.total_usage { totalUsage = d.total_usage }
        let decs = d.pending_decisions ?? []
        if pendingDecisions != decs {
            if initializedHistory, let first = decs.first, !pendingDecisions.contains(where: { $0.id == first.id }) {
                NotificationDelegate.shared.send(
                    title: "🙋 需要你拍板 · \(first.displayRepo)#\(first.number)",
                    subtitle: first.title,
                    body: first.question,
                    sound: "Ping"
                )
            }
            pendingDecisions = decs
        }
        let resDecs = d.resolved_decisions ?? []
        if resolvedDecisions != resDecs { resolvedDecisions = resDecs }
        let chats = d.chat_messages ?? []
        if chatMessages != chats { chatMessages = chats }
        let evs = d.timeline_events ?? []
        if timelineEvents != evs {
            if initializedHistory {
                let oldIDs = Set(timelineEvents.map(\.id))
                for ev in evs where !oldIDs.contains(ev.id) {
                    let actor = ev.actor ?? ""
                    let isBeta = actor == "Beta 部署" || actor == "Beta 同步"
                    let isSentinel = actor == "Beta 哨兵"
                    let isAutoMerge = actor == "自动合并" || actor == "自动补合并"
                    if isBeta && ev.kind == "done" {
                        NotificationDelegate.shared.send(
                            title: actor == "Beta 部署" ? "🚀 Beta 部署完成" : "🚀 Beta 同步完成",
                            subtitle: ev.pill ?? "koklam-plus",
                            body: ev.summary,
                            sound: "Hero"
                        )
                    } else if isBeta && (ev.kind == "error" || ev.kind == "failed") {
                        NotificationDelegate.shared.send(
                            title: "❌ Beta 部署失败",
                            subtitle: ev.pill ?? "koklam-plus",
                            body: ev.summary,
                            sound: "Basso"
                        )
                    } else if isSentinel && (ev.kind == "error" || ev.kind == "failed") {
                        NotificationDelegate.shared.send(
                            title: "🚨 Beta 服务异常",
                            subtitle: ev.pill ?? "Beta 哨兵",
                            body: ev.summary,
                            sound: "Basso"
                        )
                    } else if isAutoMerge && ev.kind == "done" {
                        NotificationDelegate.shared.send(
                            title: "🎉 PR 已自动合并",
                            subtitle: ev.pill ?? "",
                            body: ev.summary,
                            sound: "Glass"
                        )
                    }
                }
            }
            timelineEvents = evs
        }
        let cSec = d.codeup_sync_pending_sec ?? 0
        if codeupSyncPendingSec != cSec { codeupSyncPendingSec = cSec }
        if betaHealth != d.beta_health { betaHealth = d.beta_health }
        let sh = d.servers_health ?? []
        if serversHealth != sh { serversHealth = sh }
    }

    func markPRReady(repo: String = "", number: Int = 0, allDrafts: Bool = false) {
        Task {
            let ok = await post(path: "api/pr-ready", body: [
                "repo": repo,
                "number": number,
                "all_drafts": allDrafts
            ])
            showToast(ok ? (allDrafts ? "🚀 已将全部草稿转为正式 PR" : "🚀 已转为正式 PR，即将自动审合") : "转正式失败，请检查 gh 权限")
            refreshNow()
        }
    }

    func fetchDailyDigest(day: String = "") async -> DailyDigestResponse? {
        var urlStr = "http://127.0.0.1:18787/api/daily-digest"
        if !day.isEmpty { urlStr += "?day=\(day)" }
        guard let url = URL(string: urlStr) else { return nil }
        do {
            let (data, _) = try await localSession.data(from: url)
            return try JSONDecoder().decode(DailyDigestResponse.self, from: data)
        } catch {
            return nil
        }
    }

    func refreshBetaHealthNow() async -> BetaHealthSnapshot? {
        guard let url = URL(string: "http://127.0.0.1:18787/api/beta-health") else { return nil }
        do {
            let (data, _) = try await localSession.data(from: url)
            let snap = try JSONDecoder().decode(BetaHealthSnapshot.self, from: data)
            betaHealth = snap
            return snap
        } catch {
            return nil
        }
    }

    func rollbackBeta(image: String = "") {
        Task {
            let ok = await post(path: "api/beta-rollback", body: ["image": image])
            showToast(ok ? "⏪ 已触发 Beta 回滚，约 10 秒完成" : "触发回滚失败")
            refreshNow()
        }
    }

    func fetchReleasePreview() async -> ReleasePreview? {
        guard let url = URL(string: "http://127.0.0.1:18787/api/release/preview") else { return nil }
        do {
            var req = URLRequest(url: url)
            req.timeoutInterval = 35
            let (data, _) = try await localSession.data(for: req)
            return try JSONDecoder().decode(ReleasePreview.self, from: data)
        } catch {
            return nil
        }
    }

    func deployRelease(expectedSHA: String, services: [String], backupDB: Bool) {
        Task {
            let ok = await post(path: "api/release/deploy", body: [
                "confirm": true,
                "expected_sha": expectedSHA,
                "services": services,
                "backup_db": backupDB,
            ])
            showToast(ok ? "🚀 已启动生产发布，请在「进行中」查看实时进度" : "启动生产发布失败，请检查日志")
            refreshNow()
        }
    }

    func rollbackRelease(image: String) {
        Task {
            let ok = await post(path: "api/release/rollback", body: ["image": image])
            showToast(ok ? "⏪ 已触发生产回滚并等待健康检查..." : "触发生产回滚失败")
            refreshNow()
        }
    }

    func refreshServersHealthNow() async -> [ServerHealthSnapshot] {
        guard let url = URL(string: "http://127.0.0.1:18787/api/servers-health") else { return serversHealth }
        do {
            let (data, _) = try await localSession.data(from: url)
            struct Resp: Decodable { let ok: Bool; let servers: [ServerHealthSnapshot]? }
            let resp = try JSONDecoder().decode(Resp.self, from: data)
            if let list = resp.servers {
                serversHealth = list
                return list
            }
            return serversHealth
        } catch {
            return serversHealth
        }
    }

    func fetchServerLogs(serverID: String, container: String = "", lines: Int = 100) async -> String {
        var comps = URLComponents(string: "http://127.0.0.1:18787/api/server-logs")
        var items = [
            URLQueryItem(name: "id", value: serverID),
            URLQueryItem(name: "lines", value: String(lines))
        ]
        if !container.isEmpty {
            items.append(URLQueryItem(name: "container", value: container))
        }
        comps?.queryItems = items
        guard let url = comps?.url else { return "URL 错误" }
        do {
            let (data, _) = try await localSession.data(from: url)
            if let obj = try JSONSerialization.jsonObject(with: data) as? [String: Any],
               let logs = obj["logs"] as? String {
                return logs
            }
            return "无日志输出"
        } catch {
            return "拉取日志失败：\(error.localizedDescription)"
        }
    }

    func discoverServerContainers(sshHost: String) async -> (Bool, [ServerContainerConfig], String) {
        guard let url = URL(string: "http://127.0.0.1:18787/api/server-discover") else {
            return (false, [], "URL 错误")
        }
        var req = URLRequest(url: url)
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try? JSONSerialization.data(withJSONObject: ["ssh_host": sshHost])
        do {
            let (data, _) = try await localSession.data(for: req)
            struct Resp: Decodable {
                let ok: Bool
                let containers: [ServerContainerConfig]?
                let message: String?
            }
            let r = try JSONDecoder().decode(Resp.self, from: data)
            return (r.ok, r.containers ?? [], r.message ?? (r.ok ? "探测成功" : "探测失败"))
        } catch {
            return (false, [], "探测失败：\(error.localizedDescription)")
        }
    }

    func fetchBetaLogs() async -> String {
        guard let url = URL(string: "http://127.0.0.1:18787/api/beta-logs") else { return "URL 错误" }
        do {
            let (data, _) = try await localSession.data(from: url)
            if let obj = try JSONSerialization.jsonObject(with: data) as? [String: Any],
               let logs = obj["logs"] as? String {
                return logs
            }
            return "无日志输出"
        } catch {
            return "拉取 Beta 日志失败：\(error.localizedDescription)"
        }
    }

    func sendChat(_ text: String) {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        Task {
            _ = await post(path: "api/chat", body: ["text": trimmed])
            refreshNow()
        }
    }

    func triggerPOSBuild() {
        Task {
            let ok = await post(path: "api/pos-build", body: [:])
            showToast(ok ? "📦 已触发收银机 Android APK 打包（GitHub Actions）" : "触发打包失败，请确认打包工作流已合入 develop")
            refreshNow()
        }
    }

    private func notifyForHistory(_ item: HistoryItem) {
        let sub = "\(item.displayRepo)#\(item.number) (\(item.sha8)) · \(item.duration_sec)s"
        if !item.ok {
            NotificationDelegate.shared.send(title: "❌ Codex Review 失败", subtitle: sub, body: item.summary, sound: "Basso")
        } else if item.merged == true {
            let preview = (item.test_checklist?.prefix(2).joined(separator: "；")) ?? "无额外真机测试项"
            NotificationDelegate.shared.send(title: "🎉 PR 已通过并自动合并 · 请测试", subtitle: sub, body: "待测：\(preview)", sound: "Glass")
        } else if item.fix_dispatched == true {
            NotificationDelegate.shared.send(title: "🔧 已自动派回 Agent 修复", subtitle: sub, body: item.fix_note ?? item.summary, sound: "Pop")
        } else if item.verdict == "PASS" {
            NotificationDelegate.shared.send(title: "✅ KoKLam PR 评审通过", subtitle: sub, body: item.summary, sound: "Glass")
        } else if item.trigger_info.contains("MCP") || (item.fix_note ?? "").contains("MCP") {
            NotificationDelegate.shared.send(title: "⚠️ PR 建议修改（已返回原会话修复）", subtitle: sub, body: item.summary, sound: "Purr")
        } else {
            NotificationDelegate.shared.send(title: "⚠️ PR 建议修改后再合并", subtitle: sub, body: item.summary, sound: "Purr")
        }
    }

    func sendTestNotification() {
        NotificationDelegate.shared.send(
            title: "✅ KoKLam PR Bot 通知正常",
            subtitle: "原生 macOS 通知已启用",
            body: "PR 审查通过、自动派修或合并后都会在这里弹窗提醒"
        )
        showToast("已发送测试通知（如未弹出请在系统设置→通知开启 KoKLam PR Bot）")
    }

    func refreshNow() {
        let session = self.localSession
        let statusURL = self.baseURL.appendingPathComponent("api/status")
        Task {
            let decoded: BotSnapshot? = await Task.detached(priority: .userInitiated) {
                guard let (data, resp) = try? await session.data(from: statusURL),
                      let http = resp as? HTTPURLResponse, http.statusCode == 200 else { return nil }
                return try? JSONDecoder().decode(BotSnapshot.self, from: data)
            }.value
            if let d = decoded { apply(d) }
        }
    }

    func checkForUpdates(silent: Bool = false) {
        guard !checkingUpdate else { return }
        checkingUpdate = true
        let repo = Self.githubRepo
        let curVer = Self.currentVersion

        Task {
            let release: GitHubRelease? = await Task.detached(priority: .utility) {
                guard let url = URL(string: "https://api.github.com/repos/\(repo)/releases/latest") else { return nil }
                var req = URLRequest(url: url)
                req.setValue("application/vnd.github+json", forHTTPHeaderField: "Accept")
                req.timeoutInterval = 8
                guard let (data, resp) = try? await URLSession.shared.data(for: req),
                      let http = resp as? HTTPURLResponse, http.statusCode == 200 else { return nil }
                return try? JSONDecoder().decode(GitHubRelease.self, from: data)
            }.value

            self.checkingUpdate = false
            guard let rel = release else {
                if !silent { showToast("检查更新失败或暂无发布版本") }
                return
            }
            let cleanTag = rel.tag_name.trimmingCharacters(in: CharacterSet(charactersIn: "vV"))
            if cleanTag.compare(curVer, options: .numeric) == .orderedDescending {
                self.latestVersion = rel.tag_name
                self.latestReleaseURL = URL(string: rel.html_url)
                if !silent { showToast("发现新版本 \(rel.tag_name)") }
            } else {
                self.latestVersion = nil
                self.latestReleaseURL = URL(string: rel.html_url)
                if !silent { showToast("当前已是最新版 v\(curVer)") }
            }
        }
    }

    func openUpdateOrCheck() {
        if let url = latestReleaseURL, latestVersion != nil {
            NSWorkspace.shared.open(url)
        } else {
            checkForUpdates(silent: false)
        }
    }

    func triggerScan() {
        Task {
            await post(path: "api/scan", body: [:])
            showToast("已触发扫描")
            refreshNow()
        }
    }

    func togglePause() {
        Task {
            await post(path: "api/toggle-pause", body: [:])
            refreshNow()
        }
    }

    func triggerManualReview(repo: String, number: Int, note: String = "", agentSession: String = "") {
        Task {
            let ok = await post(path: "api/review", body: [
                "repo": repo,
                "number": number,
                "note": note,
                "agent_session": agentSession
            ])
            showToast(ok ? "已加入队列：\(repo.split(separator: "/").last ?? "")#\(number)" : "触发失败")
            refreshNow()
        }
    }

    func sendToAgentFix(repo: String, number: Int, reviewBody: String, agent: String, sessionID: String, note: String) {
        Task {
            let ok = await post(path: "api/fix", body: [
                "repo": repo,
                "number": number,
                "review_body": reviewBody,
                "agent": agent,
                "session_id": sessionID,
                "note": note
            ])
            showToast(ok ? "已发送给 \(agent) 修复：\(repo.split(separator: "/").last ?? "")#\(number)" : "发送修复失败")
            refreshNow()
        }
    }

    func mergePR(repo: String, number: Int) {
        Task {
            let ok = await post(path: "api/merge", body: [
                "repo": repo,
                "number": number
            ])
            showToast(ok ? "🎉 已合并 \(repo.split(separator: "/").last ?? "")#\(number)" : "合并失败，请检查日志/冲突")
            refreshNow()
        }
    }

    func syncStuckDecisions() {
        Task {
            let ok = await post(path: "api/decision/sync", body: [:])
            showToast(ok ? "已同步卡住的待拍板 PR" : "同步失败")
            refreshNow()
        }
    }

    func replyDecision(id: String, action: String, replyText: String = "") {
        Task {
            let ok = await post(path: "api/decision/reply", body: [
                "id": id,
                "action": action,
                "reply_text": replyText
            ])
            if action == "dismiss" {
                showToast(ok ? "已忽略该拍板项" : "操作失败")
            } else {
                showToast(ok ? "已授权并续接 Agent 执行" : "派发失败，请检查日志")
            }
            refreshNow()
        }
    }

    func fetchConfig() async -> BotConfigPayload? {
        let session = self.localSession
        let url = self.baseURL.appendingPathComponent("api/config")
        return await Task.detached(priority: .userInitiated) {
            guard let (data, resp) = try? await session.data(from: url),
                  let http = resp as? HTTPURLResponse, http.statusCode == 200 else { return nil }
            return try? JSONDecoder().decode(BotConfigPayload.self, from: data)
        }.value
    }

    func saveConfig(_ cfg: BotConfigPayload) async -> Bool {
        var req = URLRequest(url: baseURL.appendingPathComponent("api/config"))
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try? JSONEncoder().encode(cfg)
        do {
            let (_, resp) = try await localSession.data(for: req)
            let ok = (resp as? HTTPURLResponse)?.statusCode == 200
            if ok {
                showToast("设置已保存并生效")
                refreshNow()
            } else {
                showToast("保存设置失败")
            }
            return ok
        } catch {
            showToast("保存设置失败")
            return false
        }
    }

    @discardableResult
    private func post(path: String, body: [String: Any]) async -> Bool {
        var req = URLRequest(url: baseURL.appendingPathComponent(path))
        req.httpMethod = "POST"
        req.setValue("application/json", forHTTPHeaderField: "Content-Type")
        req.httpBody = try? JSONSerialization.data(withJSONObject: body)
        do {
            let (_, resp) = try await localSession.data(for: req)
            return (resp as? HTTPURLResponse)?.statusCode == 200
        } catch {
            return false
        }
    }

    func showToast(_ msg: String) {
        toastMessage = msg
        Task {
            try? await Task.sleep(nanoseconds: 2_200_000_000)
            if toastMessage == msg { toastMessage = nil }
        }
    }

    private var activeBetaDeploy: ActiveTask? {
        activeTasks.first { $0.id.hasPrefix("beta-deploy|") }
    }

    private func formatMenuDuration(_ sec: Int) -> String {
        if sec < 60 { return "\(sec)s" }
        return "\(sec / 60)m\(sec % 60)s"
    }

    var menuBarText: String {
        guard connected else { return "" }
        if let dep = activeBetaDeploy {
            let phase: String = {
                if let running = dep.steps?.first(where: { $0.status == "running" }) {
                    switch running.name {
                    case "拉取代码": return "拉取"
                    case "Maven 打包": return "打包"
                    case "上传产物": return "上传"
                    case "构镜像重启": return "重启"
                    default: return running.name
                    }
                }
                return "部署"
            }()
            return "Beta \(phase) \(formatMenuDuration(dep.elapsed_sec))"
        }
        if !pendingDecisions.isEmpty { return "待批 \(pendingDecisions.count)" }
        if !activeTasks.isEmpty { return "\(activeTasks.count)/\(concurrency)" }
        if codeupSyncPendingSec > 0 {
            return "Beta \(formatMenuDuration(codeupSyncPendingSec))"
        }
        return ""
    }

    var menuBarSymbol: String {
        guard connected else { return "exclamationmark.triangle" }
        if let dep = activeBetaDeploy {
            if let running = dep.steps?.first(where: { $0.status == "running" }) {
                switch running.name {
                case "拉取代码": return "arrow.down.circle.fill"
                case "Maven 打包": return "shippingbox.fill"
                case "上传产物": return "arrow.up.circle.fill"
                case "构镜像重启": return "arrow.triangle.2.circlepath.circle.fill"
                default: break
                }
            }
            return "arrow.up.circle.fill"
        }
        if !pendingDecisions.isEmpty { return "questionmark.bubble.fill" }
        if !activeTasks.isEmpty { return "bolt.circle.fill" }
        if codeupSyncPendingSec > 0 { return "clock.fill" }
        if paused { return "pause.circle" }
        return "checkmark.bubble.fill"
    }
}

