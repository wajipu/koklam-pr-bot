import SwiftUI
import AppKit
import UserNotifications

// MARK: - Popover UI

struct PopoverView: View {
    @ObservedObject var store: BotStore
    @State private var tab: PopoverTab = .prs
    @State private var expandedHistoryID: String?
    @State private var expandedTraceID: String?
    @State private var notePR: OpenPR?
    @State private var noteText = ""
    @State private var sessionText = ""

    @State private var fixTarget: HistoryItem?
    @State private var fixAgent = "codex"
    @State private var fixSessionID = ""
    @State private var fixNote = ""
    @State private var showClosedHistory = false
    @State private var showSettings = false
    @State private var decisionReplies: [String: String] = [:]

    var body: some View {
        VStack(spacing: 0) {
            topHeader
            segmentedTabs
                .padding(.horizontal, 14)
                .padding(.bottom, 10)

            Divider().opacity(0.25)

            contentArea
                .frame(maxWidth: .infinity, maxHeight: .infinity)

            Divider().opacity(0.25)
            footerBar
        }
        .frame(width: 440, height: 580)
        .overlay(alignment: .bottom) {
            if let msg = store.toastMessage {
                Text(msg)
                    .font(.system(size: 12, weight: .medium))
                    .padding(.horizontal, 12)
                    .padding(.vertical, 6)
                    .background(Color(nsColor: .controlBackgroundColor), in: Capsule())
                    .overlay(Capsule().strokeBorder(Color.white.opacity(0.2), lineWidth: 0.8))
                    .padding(.bottom, 46)
            }
        }
        .sheet(item: $notePR) { pr in
            VStack(alignment: .leading, spacing: 12) {
                Text("立即 Review \(pr.displayRepo)#\(pr.number)")
                    .font(.system(size: 14, weight: .bold))
                Text(pr.title)
                    .font(.system(size: 12))
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
                TextField("可选：重点关注项（留空直接审）", text: $noteText)
                    .textFieldStyle(.roundedBorder)
                TextField("可选：关联会话（claude / codex / agy / pi / opencode:<id>）", text: $sessionText)
                    .textFieldStyle(.roundedBorder)
                HStack {
                    Spacer()
                    Button("取消") { notePR = nil; noteText = ""; sessionText = "" }
                    Button("开始 Review") {
                        store.triggerManualReview(repo: pr.repo, number: pr.number, note: noteText, agentSession: sessionText)
                        notePR = nil
                        noteText = ""
                        sessionText = ""
                        tab = .running
                    }
                    .buttonStyle(.borderedProminent)
                    .keyboardShortcut(.defaultAction)
                }
            }
            .padding(18)
            .frame(width: 380)
        }
        .sheet(item: $fixTarget) { item in
            let agents: [(id: String, label: String)] = [
                ("codex", "Codex"),
                ("claude", "Claude"),
                ("agy", "agy"),
                ("pi", "Pi"),
                ("opencode", "OpenCode"),
            ]
            VStack(alignment: .leading, spacing: 12) {
                Text("发送 Review 建议给 Agent 修复")
                    .font(.system(size: 14, weight: .bold))
                Text("\(item.displayRepo)#\(item.number) — \(item.title)")
                    .font(.system(size: 12))
                    .foregroundStyle(.secondary)
                    .lineLimit(2)

                VStack(alignment: .leading, spacing: 6) {
                    Text("选择目标 Agent")
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(.secondary)
                    HStack(spacing: 5) {
                        ForEach(agents, id: \.id) { ag in
                            let sel = fixAgent == ag.id
                            Button {
                                fixAgent = ag.id
                            } label: {
                                Text(ag.label)
                                    .font(.system(size: 11.5, weight: sel ? .semibold : .regular))
                                    .frame(maxWidth: .infinity)
                                    .padding(.vertical, 6)
                                    .background(
                                        RoundedRectangle(cornerRadius: 7, style: .continuous)
                                            .fill(sel ? Color.accentColor : Color.primary.opacity(0.08))
                                    )
                                    .foregroundStyle(sel ? .white : .primary)
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }

                TextField("可选：会话 ID（留空则新开会话修复）", text: $fixSessionID)
                    .textFieldStyle(.roundedBorder)
                TextField("可选：附加指令（如：只修 P1 问题）", text: $fixNote)
                    .textFieldStyle(.roundedBorder)

                HStack {
                    Spacer()
                    Button("取消") { fixTarget = nil }
                    Button("发送给 \(fixAgent)") {
                        store.sendToAgentFix(
                            repo: item.repo,
                            number: item.number,
                            reviewBody: item.body,
                            agent: fixAgent,
                            sessionID: fixSessionID,
                            note: fixNote
                        )
                        fixTarget = nil
                        tab = .running
                    }
                    .buttonStyle(.borderedProminent)
                    .keyboardShortcut(.defaultAction)
                }
            }
            .padding(18)
            .frame(width: 396)
        }
        .sheet(isPresented: $showSettings) {
            SettingsSheetView(store: store) {
                showSettings = false
            }
        }
    }

    private var topHeader: some View {
        HStack(spacing: 8) {
            Image(nsImage: NSApp.applicationIconImage)
                .resizable()
                .interpolation(.high)
                .frame(width: 20, height: 20)
                .clipShape(RoundedRectangle(cornerRadius: 5, style: .continuous))
            Text("KoKLam PR Bot")
                .font(.system(size: 14.5, weight: .bold))

            statusPill

            Spacer()

            Button {
                store.openUpdateOrCheck()
            } label: {
                HStack(spacing: 3) {
                    Image(systemName: "arrow.up")
                        .font(.system(size: 10.5, weight: .bold))
                    Text(store.latestVersion ?? "更新")
                        .font(.system(size: 11, weight: .medium))
                }
                .padding(.horizontal, 8)
                .padding(.vertical, 4)
                .background(
                    (store.latestVersion != nil ? Color.accentColor.opacity(0.24) : Color.primary.opacity(0.08)),
                    in: Capsule()
                )
            }
            .buttonStyle(.plain)
            .help(store.latestVersion != nil ? "打开 GitHub 下载新版本" : "检查 GitHub Releases 更新")

            Button { store.sendTestNotification() } label: {
                Image(systemName: "bell")
                    .font(.system(size: 12.5, weight: .medium))
                    .frame(width: 22, height: 22)
            }
            .buttonStyle(.plain)
            .foregroundStyle(.secondary)
            .help("发送测试通知")

            Button { store.triggerScan() } label: {
                Image(systemName: "arrow.clockwise")
                    .font(.system(size: 13, weight: .medium))
                    .frame(width: 22, height: 22)
            }
            .buttonStyle(.plain)
            .foregroundStyle(.secondary)
            .help("立即扫描 PR")
            .disabled(!store.connected)

            Button { store.togglePause() } label: {
                Image(systemName: store.paused ? "play.fill" : "pause.fill")
                    .font(.system(size: 12, weight: .medium))
                    .frame(width: 22, height: 22)
            }
            .buttonStyle(.plain)
            .foregroundStyle(.secondary)
            .help(store.paused ? "恢复轮询" : "暂停轮询")
            .disabled(!store.connected)

            Button { showSettings = true } label: {
                Image(systemName: "gearshape")
                    .font(.system(size: 13, weight: .medium))
                    .frame(width: 22, height: 22)
            }
            .buttonStyle(.plain)
            .foregroundStyle(.secondary)
            .help("设置")
            .disabled(!store.connected)
        }
        .padding(.horizontal, 14)
        .padding(.top, 12)
        .padding(.bottom, 10)
    }

    @ViewBuilder
    private var statusPill: some View {
        let (color, label): (Color, String) = {
            guard store.connected else { return (.red, "未连接") }
            if !store.activeTasks.isEmpty { return (.orange, "审中 \(store.activeTasks.count)/\(store.concurrency)") }
            if store.status == "scanning" { return (.blue, "扫描中") }
            if store.paused { return (.gray, "已暂停") }
            return (.green, "监控中")
        }()

        HStack(spacing: 5) {
            Circle().fill(color).frame(width: 6.5, height: 6.5)
            Text(label).font(.system(size: 11, weight: .semibold))
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 3)
        .background(color.opacity(0.16), in: Capsule())
        .foregroundStyle(color)
    }

    private var segmentedTabs: some View {
        HStack(spacing: 4) {
            ForEach(PopoverTab.allCases) { t in
                let isSel = tab == t
                let count = tabCount(t)
                Button {
                    tab = t
                } label: {
                    HStack(spacing: 4) {
                        Text(t.rawValue)
                            .font(.system(size: 12.5, weight: isSel ? .semibold : .regular))
                        if let count, count > 0 {
                            Text("\(count)")
                                .font(.system(size: 11, weight: .medium, design: .monospaced))
                                .foregroundStyle(t == .running ? .orange : .secondary)
                        }
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 6)
                    .background(
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .fill(isSel ? Color.white.opacity(0.14) : Color.clear)
                    )
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            }
        }
        .padding(3)
        .background(Color.black.opacity(0.18), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
    }

    private func tabCount(_ t: PopoverTab) -> Int? {
        guard store.connected else { return nil }
        switch t {
        case .prs: return store.openPRs.count
        case .decisions: return store.pendingDecisions.count
        case .running: return store.activeTasks.count + store.pendingQueue.count
        case .history: return store.history.count
        case .logs: return nil
        }
    }

    @ViewBuilder
    private var contentArea: some View {
        if store.connected {
            switch tab {
            case .prs: prsListView
            case .decisions: decisionsTabView
            case .running: runningListView
            case .history: historyListView
            case .logs: logsListView
            }
        } else {
            VStack(spacing: 10) {
                Image(systemName: "bolt.slash")
                    .font(.system(size: 28))
                    .foregroundStyle(.secondary)
                Text("正在连接本地后台服务...")
                    .font(.system(size: 13))
                    .foregroundStyle(.secondary)
                if let err = store.lastError {
                    Text(err)
                        .font(.system(size: 10.5, design: .monospaced))
                        .foregroundStyle(.red.opacity(0.85))
                        .multilineTextAlignment(.center)
                        .padding(.horizontal, 24)
                }
                HStack(spacing: 8) {
                    Button(store.startingDaemon ? "正在启动..." : "启动后台服务") {
                        store.ensureDaemonRunning(force: true)
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)
                    .disabled(store.startingDaemon)

                    Button("重试") { store.refreshNow() }
                        .buttonStyle(.bordered)
                        .controlSize(.small)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    private var prsListView: some View {
        ScrollView {
            LazyVStack(spacing: 6) {
                if !store.pendingDecisions.isEmpty {
                    decisionsBannerSection
                }
                if !store.activeTasks.isEmpty {
                    Button { tab = .running } label: {
                        HStack(spacing: 8) {
                            ProgressView().controlSize(.small)
                            Text("正在并行 Review \(store.activeTasks.count) 个 PR，点击查看")
                                .font(.system(size: 12, weight: .medium))
                                .foregroundStyle(.orange)
                            Spacer()
                            Image(systemName: "chevron.right")
                                .font(.system(size: 11))
                                .foregroundStyle(.orange)
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 9)
                        .background(Color.orange.opacity(0.14), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    }
                    .buttonStyle(.plain)
                    .padding(.bottom, 4)
                }

                if store.openPRs.isEmpty {
                    Text("当前没有 Open PR")
                        .font(.system(size: 12.5))
                        .foregroundStyle(.secondary)
                        .padding(.top, 40)
                } else {
                    ForEach(store.openPRs) { pr in
                        HStack(spacing: 10) {
                            Circle()
                                .fill(pr.is_draft ? Color.gray : (pr.reviewed ? Color.green : Color.orange))
                                .frame(width: 8, height: 8)

                            VStack(alignment: .leading, spacing: 2) {
                                HStack(spacing: 6) {
                                    Text("\(pr.displayRepo)#\(pr.number)")
                                        .font(.system(size: 12.5, weight: .bold, design: .monospaced))
                                    Text(pr.sha8)
                                        .font(.system(size: 10.5, design: .monospaced))
                                        .foregroundStyle(.secondary)
                                    if let sess = pr.agent_session {
                                        Text(sess.split(separator: ":").first.map(String.init) ?? "agent")
                                            .font(.system(size: 9.5, weight: .semibold))
                                            .padding(.horizontal, 5)
                                            .padding(.vertical, 1)
                                            .background(Color.cyan.opacity(0.18), in: Capsule())
                                            .foregroundStyle(.cyan)
                                    }
                                }
                                Text(pr.title)
                                    .font(.system(size: 12))
                                    .foregroundStyle(.secondary)
                                    .lineLimit(1)
                            }

                            Spacer(minLength: 6)

                            if let u = URL(string: pr.url) {
                                Link(destination: u) {
                                    Image(systemName: "arrow.up.right")
                                        .font(.system(size: 11.5))
                                        .padding(6)
                                        .background(Color.primary.opacity(0.08), in: RoundedRectangle(cornerRadius: 6))
                                }
                                .buttonStyle(.plain)
                            }

                            Button("审") {
                                noteText = ""
                                sessionText = pr.agent_session ?? ""
                                notePR = pr
                            }
                            .buttonStyle(.borderedProminent)
                            .controlSize(.small)
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 9)
                        .background(Color.primary.opacity(0.05), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    }
                }
            }
            .padding(12)
        }
    }

    private var decisionsTabView: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 10) {
                HStack {
                    Text("待拍板 \(store.pendingDecisions.count) · 已处理 \(store.resolvedDecisions.count)")
                        .font(.system(size: 11.5))
                        .foregroundStyle(.secondary)
                    Spacer()
                    Button("拉取卡住 PR") {
                        store.syncStuckDecisions()
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.mini)
                }

                if store.pendingDecisions.isEmpty {
                    VStack(spacing: 8) {
                        Image(systemName: "checkmark.seal")
                            .font(.system(size: 26))
                            .foregroundStyle(.green.opacity(0.85))
                        Text("当前没有待你拍板的 PR 提问")
                            .font(.system(size: 12.5, weight: .medium))
                        Text("当 PR 涉及跨范围/接口授权、达到修复上限或原会话不可恢复时，会自动在这里发起提问；你也可以点右上角「拉取卡住 PR」。")
                            .font(.system(size: 11))
                            .foregroundStyle(.secondary)
                            .multilineTextAlignment(.center)
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 24)
                    .padding(.horizontal, 12)
                    .background(Color.primary.opacity(0.04), in: RoundedRectangle(cornerRadius: 10))
                } else {
                    decisionsBannerSection
                }

                if !store.resolvedDecisions.isEmpty {
                    Text("已处理决策记录")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(.secondary)
                        .padding(.top, 4)

                    ForEach(store.resolvedDecisions) { r in
                        VStack(alignment: .leading, spacing: 6) {
                            HStack(spacing: 6) {
                                Image(systemName: "bubble.left.and.bubble.right.fill")
                                    .font(.system(size: 10.5))
                                    .foregroundStyle(.secondary)
                                if let u = URL(string: r.url) {
                                    Link("\(r.displayRepo)#\(r.number)", destination: u)
                                        .font(.system(size: 12, weight: .bold, design: .monospaced))
                                }
                                Spacer()
                                Text(String(r.resolved_at.suffix(8)))
                                    .font(.system(size: 10, design: .monospaced))
                                    .foregroundStyle(.secondary)
                            }
                            Text(r.question)
                                .font(.system(size: 11))
                                .foregroundStyle(.secondary)
                                .lineLimit(2)

                            if !r.reply_text.isEmpty {
                                HStack {
                                    Spacer()
                                    Text(r.reply_text)
                                        .font(.system(size: 11.5, weight: .medium))
                                        .padding(.horizontal, 10)
                                        .padding(.vertical, 6)
                                        .background(Color.accentColor.opacity(0.22), in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                                }
                            }

                            Text("⚡ \(r.result_note)")
                                .font(.system(size: 10.5))
                                .foregroundStyle(r.action == "merge" ? .purple : .cyan)
                        }
                        .padding(10)
                        .background(Color.primary.opacity(0.04), in: RoundedRectangle(cornerRadius: 10))
                    }
                }
            }
            .padding(12)
        }
    }

    private var decisionsBannerSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Image(systemName: "hand.raised.fill")
                    .font(.system(size: 11.5))
                    .foregroundStyle(.yellow)
                Text("需要你拍板授权 (\(store.pendingDecisions.count))")
                    .font(.system(size: 12, weight: .bold))
                    .foregroundStyle(.yellow)
                Spacer()
            }

            ForEach(store.pendingDecisions) { dec in
                let replyBinding = Binding<String>(
                    get: { decisionReplies[dec.id] ?? "" },
                    set: { decisionReplies[dec.id] = $0 }
                )
                VStack(alignment: .leading, spacing: 7) {
                    HStack(spacing: 6) {
                        if let u = URL(string: dec.url) {
                            Link("\(dec.displayRepo)#\(dec.number)", destination: u)
                                .font(.system(size: 12.5, weight: .bold, design: .monospaced))
                        }
                        if let sess = dec.agent_session {
                            Text(sess.split(separator: ":").first.map(String.init) ?? "agent")
                                .font(.system(size: 9.5, weight: .semibold))
                                .padding(.horizontal, 5)
                                .padding(.vertical, 1)
                                .background(Color.cyan.opacity(0.18), in: Capsule())
                                .foregroundStyle(.cyan)
                        }
                        Spacer()
                        Text(String(dec.created_at.suffix(8)))
                            .font(.system(size: 10, design: .monospaced))
                            .foregroundStyle(.secondary)
                    }

                    Text(dec.question)
                        .font(.system(size: 11.5))
                        .foregroundStyle(.primary)
                        .lineLimit(3)

                    if dec.reason == "db_migration" {
                        if !dec.context.isEmpty {
                            Text(dec.context)
                                .font(.system(size: 10.5, design: .monospaced))
                                .foregroundStyle(.secondary)
                                .lineLimit(6)
                                .padding(7)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(Color.black.opacity(0.22), in: RoundedRectangle(cornerRadius: 6))
                        }

                        HStack(spacing: 6) {
                            Button("🗄️ 批准执行迁移并合并") {
                                store.replyDecision(id: dec.id, action: "approve_migration", replyText: "批准在 Beta 库执行迁移并合并")
                                tab = .running
                            }
                            .buttonStyle(.borderedProminent)
                            .tint(.green)
                            .controlSize(.mini)

                            if let u = URL(string: dec.url) {
                                Button("查看 PR") { NSWorkspace.shared.open(u) }
                                    .buttonStyle(.bordered)
                                    .controlSize(.mini)
                            }

                            Spacer()

                            Button("忽略") {
                                store.replyDecision(id: dec.id, action: "dismiss")
                            }
                            .buttonStyle(.plain)
                            .font(.system(size: 11))
                            .foregroundStyle(.secondary)
                        }
                    } else {
                        TextField("输入授权/修改决定（如：授权增加内部选店回执）", text: replyBinding)
                            .textFieldStyle(.roundedBorder)
                            .font(.system(size: 11.5))

                        HStack(spacing: 6) {
                            Button("复制修复指令") {
                                let txt = decisionReplies[dec.id] ?? ""
                                NSPasteboard.general.clearContents()
                                NSPasteboard.general.setString(dec.fixPrompt(note: txt), forType: .string)
                                store.showToast("📋 已复制修复指令，可直接粘贴给原会话")
                            }
                            .buttonStyle(.borderedProminent)
                            .controlSize(.mini)

                            Button("直接合并") {
                                store.mergePR(repo: dec.repo, number: dec.number)
                                store.replyDecision(id: dec.id, action: "dismiss")
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.mini)

                            Spacer()

                            Button("忽略") {
                                store.replyDecision(id: dec.id, action: "dismiss")
                            }
                            .buttonStyle(.plain)
                            .font(.system(size: 11))
                            .foregroundStyle(.secondary)
                        }
                    }
                }
                .padding(10)
                .background(Color.yellow.opacity(0.08), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.yellow.opacity(0.4), lineWidth: 0.9))
            }
        }
        .padding(.bottom, 6)
    }

    private var runningListView: some View {
        let mergedCount = store.history.filter { $0.merged == true }.count
        let fixedCount = store.history.filter { $0.fix_dispatched == true }.count
        let activeSources = Set(store.activeTasks.compactMap(\.source_kind))
        let isReviewing = !store.activeTasks.isEmpty

        return ScrollView {
            LazyVStack(alignment: .leading, spacing: 10) {
                // Summary Strip (like magpie's 路由 top line with token stats)
                HStack(spacing: 6) {
                    Circle()
                        .fill(isReviewing ? Color.orange : Color.green)
                        .frame(width: 7, height: 7)
                    Text("今日 \(formatTokens(store.todayUsage?.netTokens ?? 0)) token · 累计 \(formatTokens(store.totalUsage?.netTokens ?? 0))")
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(.secondary)
                    Spacer()
                    Text("合并 \(mergedCount) · 派修 \(fixedCount)")
                        .font(.system(size: 11))
                        .foregroundStyle(.secondary)
                }
                .padding(.horizontal, 2)

                // Visual Topology Diagram (Source -> Bot -> Review / Fix / Merge)
                PipelineTopologyCard(
                    isReviewing: isReviewing,
                    activeCount: store.activeTasks.count,
                    activeSources: activeSources,
                    hasMerged: mergedCount > 0,
                    hasFixed: fixedCount > 0
                )

                // Live Active Pipelines
                ForEach(store.activeTasks) { t in
                    VStack(alignment: .leading, spacing: 7) {
                        HStack(spacing: 6) {
                            Text("Worker #\(t.worker_id)")
                                .font(.system(size: 10, weight: .bold))
                                .padding(.horizontal, 6)
                                .padding(.vertical, 2)
                                .background(Color.orange.opacity(0.2), in: Capsule())
                                .foregroundStyle(.orange)
                            if let u = URL(string: t.url) {
                                Link("\(t.displayRepo)#\(t.number)", destination: u)
                                    .font(.system(size: 12.5, weight: .bold, design: .monospaced))
                            }
                            Text(sourceLabel(t.source_kind))
                                .font(.system(size: 10))
                                .padding(.horizontal, 5)
                                .padding(.vertical, 1)
                                .background(Color.primary.opacity(0.08), in: Capsule())
                                .foregroundStyle(.secondary)
                            Spacer()
                            ProgressView().controlSize(.small)
                            Text("\(t.elapsed_sec)s")
                                .font(.system(size: 11, weight: .semibold, design: .monospaced))
                                .foregroundStyle(.secondary)
                        }

                        if let steps = t.steps, !steps.isEmpty {
                            stepChainRow(steps)
                        }

                        Text(t.safeLiveLines.isEmpty ? t.stage : t.safeLiveLines.suffix(5).joined(separator: "\n"))
                            .font(.system(size: 10.5, design: .monospaced))
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .lineLimit(5)
                            .padding(8)
                            .background(Color.black.opacity(0.26), in: RoundedRectangle(cornerRadius: 8))
                    }
                    .padding(11)
                    .background(Color.primary.opacity(0.05), in: RoundedRectangle(cornerRadius: 11))
                    .overlay(RoundedRectangle(cornerRadius: 11).strokeBorder(Color.orange.opacity(0.45), lineWidth: 0.9))
                }

                if !store.pendingQueue.isEmpty {
                    Text("等待队列 (\(store.pendingQueue.count))")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(.secondary)
                    ForEach(store.pendingQueue) { q in
                        HStack {
                            Text("\(q.displayRepo)#\(q.number)")
                                .font(.system(size: 12, weight: .bold, design: .monospaced))
                            Text(q.title).font(.system(size: 11.5)).lineLimit(1).foregroundStyle(.secondary)
                            Spacer()
                            Text(q.sha8).font(.system(size: 10.5, design: .monospaced)).foregroundStyle(.secondary)
                        }
                        .padding(9)
                        .background(Color.primary.opacity(0.04), in: RoundedRectangle(cornerRadius: 8))
                    }
                }

                // Recent Execution Trace Cards (magpie 路由 list style)
                if !store.history.isEmpty {
                    Text("最近链路轨迹")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(.secondary)
                        .padding(.top, 2)

                    let openKeysTrace = Set(store.openPRs.map { "\($0.repo)#\($0.number)" })
                    ForEach(store.history.prefix(15)) { item in
                        let isExp = expandedTraceID == item.id
                        let isStillOpen = item.merged != true && openKeysTrace.contains("\(item.repo)#\(item.number)")
                        VStack(alignment: .leading, spacing: 6) {
                            Button {
                                expandedTraceID = isExp ? nil : item.id
                            } label: {
                                VStack(alignment: .leading, spacing: 5) {
                                    HStack(spacing: 6) {
                                        Circle()
                                            .fill(isStillOpen ? outcomeColor(item) : Color.purple)
                                            .frame(width: 7, height: 7)
                                        Text("\(item.displayRepo)#\(item.number)")
                                            .font(.system(size: 12.5, weight: .bold, design: .monospaced))
                                            .foregroundStyle(.blue)
                                        Text(sourceLabel(item.source_kind))
                                            .font(.system(size: 10))
                                            .padding(.horizontal, 5)
                                            .padding(.vertical, 1)
                                            .background(Color.primary.opacity(0.08), in: Capsule())
                                            .foregroundStyle(.secondary)
                                        Text(isStillOpen ? outcomeLabel(item) : "已合并/关闭")
                                            .font(.system(size: 10, weight: .semibold))
                                            .padding(.horizontal, 6)
                                            .padding(.vertical, 1.5)
                                            .background((isStillOpen ? outcomeColor(item) : Color.purple).opacity(0.18), in: Capsule())
                                            .foregroundStyle(isStillOpen ? outcomeColor(item) : Color.purple)
                                        Spacer()
                                        Text(String(item.finished_at.suffix(8)))
                                            .font(.system(size: 10.5, design: .monospaced))
                                            .foregroundStyle(.secondary)
                                        Image(systemName: isExp ? "chevron.down" : "chevron.right")
                                            .font(.system(size: 10))
                                            .foregroundStyle(.secondary)
                                    }

                                    if let steps = item.steps, !steps.isEmpty {
                                        stepChainRow(steps)
                                    } else {
                                        Text("→ \(sourceLabel(item.source_kind)) → Codex Review → \(outcomeLabel(item))")
                                            .font(.system(size: 11))
                                            .foregroundStyle(.secondary)
                                    }

                                    HStack {
                                        Text(item.title)
                                            .font(.system(size: 11))
                                            .foregroundStyle(.secondary)
                                            .lineLimit(1)
                                        Spacer()
                                        if let u = item.usage, u.netTokens > 0 {
                                            Text("\(formatTokens(u.netTokens)) token ·")
                                                .font(.system(size: 10.5, design: .monospaced))
                                                .foregroundStyle(.cyan.opacity(0.9))
                                        }
                                        Text("\(item.duration_sec)s")
                                            .font(.system(size: 10.5, design: .monospaced))
                                            .foregroundStyle(.secondary)
                                    }
                                }
                                .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)

                            if isExp {
                                Divider().opacity(0.25)
                                if let steps = item.steps, !steps.isEmpty {
                                    VStack(alignment: .leading, spacing: 5) {
                                        ForEach(Array(steps.enumerated()), id: \.offset) { _, st in
                                            let c: Color = st.status == "done" ? .green : (st.status == "running" ? .orange : .red)
                                            HStack(alignment: .top, spacing: 6) {
                                                Circle().fill(c).frame(width: 6, height: 6).padding(.top, 4)
                                                Text(st.name)
                                                    .font(.system(size: 11, weight: .semibold))
                                                    .frame(width: 62, alignment: .leading)
                                                Text(st.detail)
                                                    .font(.system(size: 11))
                                                    .foregroundStyle(.secondary)
                                                    .frame(maxWidth: .infinity, alignment: .leading)
                                                if st.duration_sec > 0 {
                                                    Text("\(st.duration_sec)s")
                                                        .font(.system(size: 10, design: .monospaced))
                                                        .foregroundStyle(.secondary)
                                                }
                                            }
                                        }
                                    }
                                    .padding(8)
                                    .background(Color.black.opacity(0.22), in: RoundedRectangle(cornerRadius: 8))
                                }

                                if let note = item.fix_note, !note.isEmpty {
                                    Text("🔧 \(note)")
                                        .font(.system(size: 11))
                                        .foregroundStyle(.blue)
                                }

                                ScrollView {
                                    Text(item.body)
                                        .font(.system(size: 10.5, design: .monospaced))
                                        .frame(maxWidth: .infinity, alignment: .leading)
                                        .textSelection(.enabled)
                                }
                                .frame(maxHeight: 140)
                                .padding(8)
                                .background(Color.black.opacity(0.25), in: RoundedRectangle(cornerRadius: 8))

                                HStack(spacing: 6) {
                                    Text(item.sha8)
                                        .font(.system(size: 10.5, design: .monospaced))
                                        .foregroundStyle(.secondary)
                                    Spacer()
                                    if let u = URL(string: item.url) {
                                        Link("GitHub", destination: u)
                                            .font(.system(size: 11))
                                    }
                                    Button("复制指令") {
                                        let prompt = "请按以下 Codex PR Review 建议修复 PR \(item.repo)#\(item.number)（\(item.title)），修复后运行必要测试并 push 到该 PR 分支：\n\n\(item.body)"
                                        NSPasteboard.general.clearContents()
                                        NSPasteboard.general.setString(prompt, forType: .string)
                                        store.showToast("已复制修复指令")
                                    }
                                    .buttonStyle(.bordered)
                                    .controlSize(.mini)

                                    if isStillOpen {
                                        Button("继续修复") {
                                            if let open = store.openPRs.first(where: { $0.repo == item.repo && $0.number == item.number }),
                                               let sess = open.agent_session,
                                               sess.contains(":") {
                                                let parts = sess.split(separator: ":", maxSplits: 1)
                                                fixAgent = String(parts[0])
                                                fixSessionID = String(parts[1])
                                            } else {
                                                fixAgent = item.fixer_agent ?? "codex"
                                                fixSessionID = ""
                                            }
                                            fixNote = ""
                                            fixTarget = item
                                        }
                                        .buttonStyle(.bordered)
                                        .controlSize(.mini)

                                        Button("直接合并") {
                                            store.mergePR(repo: item.repo, number: item.number)
                                        }
                                        .buttonStyle(.borderedProminent)
                                        .controlSize(.mini)
                                    }
                                }
                            }
                        }
                        .padding(.horizontal, 11)
                        .padding(.vertical, 9)
                        .background(Color.primary.opacity(0.05), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    }
                }
            }
            .padding(12)
        }
    }

    private func stepChainRow(_ steps: [PipelineStep]) -> some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 4) {
                ForEach(Array(steps.enumerated()), id: \.offset) { idx, st in
                    if idx > 0 {
                        Image(systemName: "arrow.right")
                            .font(.system(size: 8.5, weight: .bold))
                            .foregroundStyle(.secondary.opacity(0.7))
                    }
                    let c: Color = st.status == "done" ? .green : (st.status == "running" ? .orange : .red)
                    HStack(spacing: 3) {
                        Circle().fill(c).frame(width: 5, height: 5)
                        Text(st.name)
                            .font(.system(size: 10.5, weight: .medium))
                        if st.duration_sec > 0 {
                            Text("\(st.duration_sec)s")
                                .font(.system(size: 9.5, design: .monospaced))
                                .foregroundStyle(.secondary)
                        }
                    }
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2.5)
                    .background(c.opacity(0.12), in: Capsule())
                }
            }
        }
    }

    private func formatTokens(_ n: Int64) -> String {
        if n >= 10_000 {
            return String(format: "%.1f 万", Double(n) / 10_000.0)
        }
        if n >= 1_000 {
            return String(format: "%.1fk", Double(n) / 1_000.0)
        }
        return "\(n)"
    }

    private func sourceLabel(_ kind: String?) -> String {
        switch kind {
        case "comment": return "@评论"
        case "manual": return "手动"
        default: return "新PR"
        }
    }

    private func outcomeLabel(_ item: HistoryItem) -> String {
        if item.merged == true { return "已合并" }
        if item.fix_dispatched == true {
            return item.fixer_agent.map { "\($0) 派修" } ?? "已派修"
        }
        if !item.ok { return "失败" }
        if item.verdict == "PASS" { return "通过" }
        return "需修改"
    }

    private func outcomeColor(_ item: HistoryItem) -> Color {
        if item.merged == true { return .purple }
        if item.fix_dispatched == true { return .blue }
        if !item.ok { return .red }
        if item.verdict == "PASS" { return .green }
        return .orange
    }

    private var historyListView: some View {
        let openKeys = Set(store.openPRs.map { "\($0.repo)#\($0.number)" })
        let isOpenPR: (HistoryItem) -> Bool = { item in
            item.merged != true && openKeys.contains("\(item.repo)#\(item.number)")
        }
        let sortedAll = store.history.sorted { a, b in
            let oa = isOpenPR(a), ob = isOpenPR(b)
            if oa != ob { return oa }
            return a.finished_at > b.finished_at
        }
        // In "未合并" mode, deduplicate by PR (keep only the latest run per open PR)
        var seenPRs = Set<String>()
        var roundCounts: [String: Int] = [:]
        for h in sortedAll where isOpenPR(h) {
            let k = "\(h.repo)#\(h.number)"
            roundCounts[k, default: 0] += 1
        }
        let openLatest: [HistoryItem] = sortedAll.filter { h in
            guard isOpenPR(h) else { return false }
            let k = "\(h.repo)#\(h.number)"
            if seenPRs.contains(k) { return false }
            seenPRs.insert(k)
            return true
        }
        let visibleItems = showClosedHistory ? sortedAll : openLatest
        let hiddenCount = sortedAll.count - openLatest.count

        return VStack(spacing: 0) {
            HStack(spacing: 6) {
                Button("未合并 (\(openLatest.count))") {
                    showClosedHistory = false
                }
                .buttonStyle(.plain)
                .font(.system(size: 11, weight: !showClosedHistory ? .semibold : .regular))
                .padding(.horizontal, 9)
                .padding(.vertical, 4)
                .background(!showClosedHistory ? Color.accentColor.opacity(0.22) : Color.primary.opacity(0.06), in: Capsule())

                Button("全部记录 (\(sortedAll.count))") {
                    showClosedHistory = true
                }
                .buttonStyle(.plain)
                .font(.system(size: 11, weight: showClosedHistory ? .semibold : .regular))
                .padding(.horizontal, 9)
                .padding(.vertical, 4)
                .background(showClosedHistory ? Color.accentColor.opacity(0.22) : Color.primary.opacity(0.06), in: Capsule())

                Spacer()
                if hiddenCount > 0 && !showClosedHistory {
                    Text("已折叠 \(hiddenCount) 条旧轮次/已合并")
                        .font(.system(size: 10.5))
                        .foregroundStyle(.secondary)
                }
            }
            .padding(.horizontal, 12)
            .padding(.top, 10)
            .padding(.bottom, 6)

            ScrollView {
                LazyVStack(spacing: 6) {
                    if visibleItems.isEmpty {
                        Text(showClosedHistory ? "暂无 Review 历史" : "当前没有未合并的 PR 审查记录（可切到「全部」查看已合并历史）")
                            .font(.system(size: 12))
                            .foregroundStyle(.secondary)
                            .multilineTextAlignment(.center)
                            .padding(.top, 50)
                            .padding(.horizontal, 20)
                    } else {
                        ForEach(visibleItems) { item in
                            let openNow = isOpenPR(item)
                            let isExp = expandedHistoryID == item.id
                            VStack(alignment: .leading, spacing: 6) {
                                Button {
                                    expandedHistoryID = isExp ? nil : item.id
                                } label: {
                                    HStack(spacing: 8) {
                                        Circle()
                                            .fill(!openNow ? Color.gray : (item.ok ? Color.green : Color.red))
                                            .frame(width: 8, height: 8)
                                        VStack(alignment: .leading, spacing: 2) {
                                            HStack(spacing: 6) {
                                                Text("\(item.displayRepo)#\(item.number)")
                                                    .font(.system(size: 12.5, weight: .bold, design: .monospaced))
                                                if !showClosedHistory, let rc = roundCounts["\(item.repo)#\(item.number)"], rc > 1 {
                                                    Text("×\(rc)")
                                                        .font(.system(size: 9.5, weight: .semibold, design: .monospaced))
                                                        .padding(.horizontal, 4)
                                                        .padding(.vertical, 1)
                                                        .background(Color.primary.opacity(0.09), in: Capsule())
                                                        .foregroundStyle(.secondary)
                                                }
                                                if item.merged == true || !openNow {
                                                    Text(item.merged == true ? "已合并" : "已关闭/合并")
                                                        .font(.system(size: 9.5, weight: .semibold))
                                                        .padding(.horizontal, 5)
                                                        .padding(.vertical, 1)
                                                        .background(Color.purple.opacity(0.20), in: Capsule())
                                                        .foregroundStyle(.purple)
                                                } else if item.fix_dispatched == true {
                                                    Text("已派修")
                                                        .font(.system(size: 9.5, weight: .bold))
                                                        .padding(.horizontal, 5)
                                                        .padding(.vertical, 1)
                                                        .background(Color.blue.opacity(0.22), in: Capsule())
                                                        .foregroundStyle(.blue)
                                                }
                                                Text("\(item.duration_sec)s")
                                                    .font(.system(size: 10.5, design: .monospaced))
                                                    .foregroundStyle(.secondary)
                                                if let u = item.usage, u.netTokens > 0 {
                                                    Text("\(formatTokens(u.netTokens)) tok")
                                                        .font(.system(size: 10, design: .monospaced))
                                                        .foregroundStyle(.cyan.opacity(0.9))
                                                }
                                            }
                                            Text(item.summary)
                                                .font(.system(size: 11.5))
                                                .foregroundStyle(.secondary)
                                                .lineLimit(1)
                                        }
                                        Spacer()
                                        Image(systemName: isExp ? "chevron.down" : "chevron.right")
                                            .font(.system(size: 11))
                                            .foregroundStyle(.secondary)
                                    }
                                    .contentShape(Rectangle())
                                }
                                .buttonStyle(.plain)

                                if isExp {
                                    Divider().opacity(0.25)
                                    if let tests = item.test_checklist, !tests.isEmpty {
                                        VStack(alignment: .leading, spacing: 4) {
                                            HStack {
                                                Text("🧪 待测试功能清单")
                                                    .font(.system(size: 11, weight: .bold))
                                                    .foregroundStyle(.green)
                                                Spacer()
                                                Button("复制清单") {
                                                    let txt = tests.map { "- [ ] \($0)" }.joined(separator: "\n")
                                                    NSPasteboard.general.clearContents()
                                                    NSPasteboard.general.setString(txt, forType: .string)
                                                    store.showToast("已复制待测试清单")
                                                }
                                                .buttonStyle(.bordered)
                                                .controlSize(.mini)
                                            }
                                            ForEach(Array(tests.enumerated()), id: \.offset) { _, t in
                                                Text("• \(t)")
                                                    .font(.system(size: 11))
                                                    .frame(maxWidth: .infinity, alignment: .leading)
                                            }
                                        }
                                        .padding(8)
                                        .background(Color.green.opacity(0.10), in: RoundedRectangle(cornerRadius: 8))
                                    }
                                    if let u = item.usage, u.total_tokens > 0 {
                                        let net = max(0, u.input_tokens - u.cached_tokens) + u.output_tokens
                                        Text("实际消耗：\(formatTokens(net))（新增输入 \(formatTokens(max(0, u.input_tokens - u.cached_tokens))) · 输出 \(formatTokens(u.output_tokens)) · 缓存命中 \(formatTokens(u.cached_tokens))）")
                                            .font(.system(size: 10.5, design: .monospaced))
                                            .foregroundStyle(.cyan.opacity(0.9))
                                    }
                                    if let note = item.fix_note, !note.isEmpty {
                                        Text("🔧 \(note)")
                                            .font(.system(size: 11))
                                            .foregroundStyle(.blue)
                                    }
                                    ScrollView {
                                        Text(item.body)
                                            .font(.system(size: 11, design: .monospaced))
                                            .frame(maxWidth: .infinity, alignment: .leading)
                                            .textSelection(.enabled)
                                    }
                                    .frame(maxHeight: 170)
                                    .padding(8)
                                    .background(Color.black.opacity(0.25), in: RoundedRectangle(cornerRadius: 8))

                                    HStack(spacing: 6) {
                                        Text(String(item.finished_at.suffix(8)))
                                            .font(.system(size: 10.5, design: .monospaced))
                                            .foregroundStyle(.secondary)
                                        Spacer()
                                        if let u = URL(string: item.url) {
                                            Link("GitHub", destination: u).font(.system(size: 11))
                                        }
                                        Button("复制修复指令") {
                                            let prompt = "请按以下 Codex PR Review 建议修复 PR \(item.repo)#\(item.number)（\(item.title)），修复后运行必要测试并 push 到该 PR 分支：\n\n\(item.body)"
                                            NSPasteboard.general.clearContents()
                                            NSPasteboard.general.setString(prompt, forType: .string)
                                            store.showToast("已复制修复指令，可直接粘贴给原 Agent 会话")
                                        }
                                        .buttonStyle(.bordered)
                                        .controlSize(.mini)

                                        if openNow {
                                            Button("发给 Agent") {
                                                if let open = store.openPRs.first(where: { $0.repo == item.repo && $0.number == item.number }),
                                                   let sess = open.agent_session,
                                                   sess.contains(":") {
                                                    let parts = sess.split(separator: ":", maxSplits: 1)
                                                    fixAgent = String(parts[0])
                                                    fixSessionID = String(parts[1])
                                                } else {
                                                    fixAgent = item.fixer_agent ?? "codex"
                                                    fixSessionID = ""
                                                }
                                                fixNote = ""
                                                fixTarget = item
                                            }
                                            .buttonStyle(.borderedProminent)
                                            .controlSize(.mini)
                                        }
                                    }
                                }
                            }
                            .padding(.horizontal, 12)
                            .padding(.vertical, 9)
                            .opacity(openNow ? 1.0 : 0.65)
                            .background(Color.primary.opacity(0.05), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                        }
                    }
                }
                .padding(.horizontal, 12)
                .padding(.bottom, 12)
            }
        }
    }

    private var logsListView: some View {
        VStack(spacing: 8) {
            HStack {
                Text("最近 \(store.logs.count) 条日志")
                    .font(.system(size: 11))
                    .foregroundStyle(.secondary)
                Spacer()
                Button("复制全部") {
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(store.logs.joined(separator: "\n"), forType: .string)
                    store.showToast("已复制日志")
                }
                .buttonStyle(.bordered)
                .controlSize(.mini)
            }
            .padding(.horizontal, 12)
            .padding(.top, 8)

            ScrollView {
                LazyVStack(alignment: .leading, spacing: 3) {
                    ForEach(Array(store.logs.suffix(80).enumerated()), id: \.offset) { _, line in
                        Text(line)
                            .font(.system(size: 10.5, design: .monospaced))
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                }
                .padding(10)
            }
            .background(Color.black.opacity(0.26), in: RoundedRectangle(cornerRadius: 10))
            .padding(.horizontal, 12)
            .padding(.bottom, 10)
        }
    }

    private var footerBar: some View {
        HStack {
            if store.connected {
                let next = store.paused ? "轮询已暂停" : "下次扫描 \(store.nextScanInSec ?? 0)s"
                Text("v\(BotStore.currentVersion) · \(next) · 并发 \(store.concurrency)")
                    .font(.system(size: 11.5))
                    .foregroundStyle(.secondary)
            } else {
                Text("v\(BotStore.currentVersion) · 后台未连接")
                    .font(.system(size: 11.5))
                    .foregroundStyle(.secondary)
            }
            Spacer()
            Button("退出") { NSApp.terminate(nil) }
                .buttonStyle(.plain)
                .font(.system(size: 12))
                .foregroundStyle(.secondary)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9)
    }
}

