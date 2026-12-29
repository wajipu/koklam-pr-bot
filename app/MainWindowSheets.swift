import SwiftUI
import AppKit
import UserNotifications

extension MainStreamWindowView {
    // MARK: - Auxiliary Sheets (Open PRs & Logs)

    var openPRsSheetView: some View {
        let readyPRs = store.openPRs.filter { !$0.is_draft }
        let draftPRs = store.openPRs.filter { $0.is_draft }
        let visiblePRs: [OpenPR] = {
            switch selectedOpenPRFilter {
            case .ready: return readyPRs
            case .draft: return draftPRs
            case .all: return readyPRs + draftPRs
            }
        }()

        return VStack(spacing: 0) {
            HStack {
                Text("Open PR 列表 (\(store.openPRs.count))")
                    .font(.system(size: 14, weight: .bold))
                Spacer()
                Button("评审正式 PR") {
                    showOpenPRsSheet = false
                    selectedSegment = .running
                    store.sendChat("open 都看下吧")
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.small)
                .disabled(readyPRs.isEmpty)
                Button("关闭") { showOpenPRsSheet = false }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
            }
            .padding(.horizontal, 14)
            .padding(.top, 14)
            .padding(.bottom, 10)

            // Segmented control: 正式 PR / 草稿 Draft / 全部
            HStack(spacing: 6) {
                ForEach(OpenPRFilter.allCases) { seg in
                    let isSelected = selectedOpenPRFilter == seg
                    let count: Int = {
                        switch seg {
                        case .ready: return readyPRs.count
                        case .draft: return draftPRs.count
                        case .all: return store.openPRs.count
                        }
                    }()
                    Button {
                        withAnimation(.easeInOut(duration: 0.14)) {
                            selectedOpenPRFilter = seg
                        }
                    } label: {
                        HStack(spacing: 5) {
                            Text(seg.rawValue)
                                .font(.system(size: 11.5, weight: isSelected ? .semibold : .medium))
                            Text("\(count)")
                                .font(.system(size: 10, weight: .semibold, design: .monospaced))
                                .padding(.horizontal, 5)
                                .padding(.vertical, 1)
                                .background(
                                    (seg == .ready && count > 0)
                                        ? Color.green.opacity(isSelected ? 0.3 : 0.18)
                                        : (seg == .draft && count > 0 ? Color.yellow.opacity(isSelected ? 0.25 : 0.14) : Color.white.opacity(0.08)),
                                    in: Capsule()
                                )
                                .foregroundStyle(
                                    (seg == .ready && count > 0)
                                        ? Color.green
                                        : (seg == .draft && count > 0 ? Color.yellow : .white.opacity(0.6))
                                )
                        }
                        .foregroundStyle(.white.opacity(isSelected ? 0.95 : 0.55))
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 5.5)
                        .background(isSelected ? Color.white.opacity(0.11) : Color.clear, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(3)
            .background(Color.white.opacity(0.045), in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 8, style: .continuous).strokeBorder(Color.white.opacity(0.07), lineWidth: 0.7))
            .padding(.horizontal, 14)
            .padding(.bottom, 10)

            if selectedOpenPRFilter == .draft && !draftPRs.isEmpty {
                HStack(spacing: 6) {
                    Image(systemName: "info.circle")
                        .font(.system(size: 11))
                        .foregroundStyle(.yellow.opacity(0.8))
                    Text("草稿 PR 默认跳过自动审合；可点右侧「转正式」或一键全部放行。")
                        .font(.system(size: 11))
                        .foregroundStyle(.white.opacity(0.55))
                    Spacer()
                    Button("一键全转正式 (\(draftPRs.count))") {
                        store.markPRReady(allDrafts: true)
                        selectedOpenPRFilter = .ready
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.mini)
                }
                .padding(.horizontal, 14)
                .padding(.bottom, 8)
            }

            Divider().opacity(0.2)

            if visiblePRs.isEmpty {
                VStack(spacing: 8) {
                    Image(systemName: "tray")
                        .font(.system(size: 22))
                        .foregroundStyle(.white.opacity(0.28))
                    Text("当前分类下没有 Open PR")
                        .font(.system(size: 12.5))
                        .foregroundStyle(.white.opacity(0.45))
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollView {
                    LazyVStack(spacing: 8) {
                        ForEach(visiblePRs) { pr in
                            HStack(spacing: 10) {
                                VStack(alignment: .leading, spacing: 4) {
                                    HStack(spacing: 6) {
                                        Text("\(pr.displayRepo)#\(pr.number)")
                                            .font(.system(size: 12, weight: .semibold, design: .monospaced))
                                            .foregroundStyle(.cyan)
                                        if pr.is_draft {
                                            Text("Draft")
                                                .font(.system(size: 9.5, weight: .semibold))
                                                .foregroundStyle(.yellow.opacity(0.9))
                                                .padding(.horizontal, 5)
                                                .padding(.vertical, 1.5)
                                                .background(Color.yellow.opacity(0.16), in: Capsule())
                                        } else {
                                            Text(pr.reviewed ? "已审" : "待审")
                                                .font(.system(size: 9.5, weight: .semibold))
                                                .foregroundStyle(pr.reviewed ? .green.opacity(0.9) : .orange.opacity(0.9))
                                                .padding(.horizontal, 5)
                                                .padding(.vertical, 1.5)
                                                .background((pr.reviewed ? Color.green : Color.orange).opacity(0.16), in: Capsule())
                                        }
                                        Text(pr.title)
                                            .font(.system(size: 12.5, weight: .medium))
                                            .lineLimit(1)
                                    }
                                    Text("\(pr.head) → \(pr.base) · \(pr.sha8)")
                                        .font(.system(size: 11, design: .monospaced))
                                        .foregroundStyle(.secondary)
                                }
                                Spacer()
                                if pr.is_draft {
                                    Button("转正式") {
                                        store.markPRReady(repo: pr.repo, number: pr.number)
                                    }
                                    .buttonStyle(.borderedProminent)
                                    .controlSize(.small)
                                }
                                Button("评审") {
                                    selectedSegment = .running
                                    store.triggerManualReview(repo: pr.repo, number: pr.number, note: "", agentSession: "")
                                    showOpenPRsSheet = false
                                }
                                .buttonStyle(.bordered)
                                .controlSize(.small)
                                if let u = URL(string: pr.url) {
                                    Button("打开") { NSWorkspace.shared.open(u) }
                                        .buttonStyle(.plain)
                                        .font(.system(size: 11.5))
                                        .foregroundStyle(.secondary)
                                }
                            }
                            .padding(10)
                            .background(Color.white.opacity(0.05), in: RoundedRectangle(cornerRadius: 8))
                        }
                    }
                    .padding(14)
                }
            }
        }
        .frame(width: isPopover ? 500 : 580, height: 480)
    }

    var logsSheetView: some View {
        VStack(spacing: 0) {
            HStack {
                Text("后台运行日志")
                    .font(.system(size: 14, weight: .bold))
                Spacer()
                Button("关闭") { showLogsSheet = false }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
            }
            .padding(14)
            Divider().opacity(0.2)
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 4) {
                    ForEach(Array(store.logs.suffix(120).enumerated()), id: \.offset) { _, line in
                        Text(line)
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(.white.opacity(0.78))
                            .textSelection(.enabled)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                }
                .padding(14)
            }
        }
        .frame(width: isPopover ? 500 : 620, height: 460)
    }

    var dailyDigestSheetView: some View {
        VStack(spacing: 0) {
            HStack {
                Label("今日变更与提测汇总", systemImage: "doc.on.clipboard")
                    .font(.system(size: 14, weight: .bold))
                Spacer()
                Button("一键复制") {
                    NSPasteboard.general.clearContents()
                    NSPasteboard.general.setString(digestMarkdown, forType: .string)
                    store.showToast("📋 已复制今日变更与提测汇总到剪贴板")
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.small)
                .disabled(digestMarkdown.isEmpty || digestLoading)
                Button("关闭") { showDigestSheet = false }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
            }
            .padding(14)
            Divider().opacity(0.2)
            if digestLoading {
                ProgressView("正在汇总今日合并记录与待测清单...")
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollView {
                    Text(digestMarkdown.isEmpty ? "暂无数据" : digestMarkdown)
                        .font(.system(size: 12, design: .monospaced))
                        .foregroundStyle(.white.opacity(0.86))
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(14)
                }
            }
        }
        .frame(width: isPopover ? 500 : 620, height: 460)
        .task {
            digestLoading = true
            let dayArg = (selectedHistoryDay != "ALL" && selectedHistoryDay.contains("-")) ? selectedHistoryDay : ""
            if let res = await store.fetchDailyDigest(day: dayArg) {
                digestMarkdown = res.markdown
            } else {
                digestMarkdown = "汇总失败，请确认后台服务运行正常。"
            }
            digestLoading = false
        }
    }

    var betaHealthSheetView: some View {
        let allServers = store.serversHealth
        let activeSrv: ServerHealthSnapshot? = allServers.first(where: { $0.id == selectedServerID }) ?? allServers.first
        let rollbackList = (activeSrv?.rollback_images ?? []).filter { $0 != activeSrv?.current_image }
        return VStack(spacing: 0) {
            HStack(spacing: 8) {
                Label("服务器状态巡检", systemImage: "server.rack")
                    .font(.system(size: 14, weight: .bold))
                Spacer()
                if activeSrv?.id == "release" {
                    Button("🚀 发布生产") {
                        showBetaHealthSheet = false
                        showReleaseDeploySheet = true
                    }
                    .buttonStyle(.borderedProminent)
                    .tint(.orange)
                    .controlSize(.small)
                }
                Button("管理服务器") {
                    showBetaHealthSheet = false
                    showSettings = true
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                Button(betaHealthRefreshing ? "巡检中..." : "刷新全部") {
                    betaHealthRefreshing = true
                    Task {
                        _ = await store.refreshServersHealthNow()
                        betaHealthRefreshing = false
                    }
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .disabled(betaHealthRefreshing)
                Button("关闭") { showBetaHealthSheet = false }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
            }
            .padding(14)

            if allServers.count > 1 {
                HStack(spacing: 6) {
                    ForEach(allServers) { srv in
                        let sel = srv.id == activeSrv?.id
                        let dotCol: Color = !srv.reachable ? .orange : (srv.all_healthy ? .green : .red)
                        Button {
                            selectedServerID = srv.id
                            selectedLogContainer = srv.primary_container ?? srv.services.first?.name ?? ""
                            betaLogsText = ""
                        } label: {
                            HStack(spacing: 5) {
                                Circle().fill(dotCol).frame(width: 6, height: 6)
                                Text(srv.name)
                                    .font(.system(size: 12, weight: sel ? .semibold : .regular))
                                Text("(\(srv.ssh_host))")
                                    .font(.system(size: 10.5, design: .monospaced))
                                    .foregroundStyle(.secondary)
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .background(sel ? Color.accentColor.opacity(0.24) : Color.white.opacity(0.05), in: RoundedRectangle(cornerRadius: 7))
                            .overlay(RoundedRectangle(cornerRadius: 7).strokeBorder(sel ? Color.accentColor.opacity(0.65) : Color.white.opacity(0.08), lineWidth: 0.8))
                        }
                        .buttonStyle(.plain)
                    }
                    Spacer()
                }
                .padding(.horizontal, 14)
                .padding(.bottom, 10)
            }
            Divider().opacity(0.2)

            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    if let srv = activeSrv {
                        // Services list
                        VStack(alignment: .leading, spacing: 8) {
                            HStack {
                                Text("\(srv.name) 容器状态 · \(srv.ssh_host)")
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(.secondary)
                                Spacer()
                                Text(srv.reachable ? (srv.all_healthy ? "全部健康" : "存在异常") : "SSH 不可达")
                                    .font(.system(size: 11, weight: .semibold))
                                    .foregroundStyle(srv.reachable ? (srv.all_healthy ? .green : .red) : .orange)
                            }
                            if let err = srv.error, !err.isEmpty {
                                Text("连接错误：\(err)")
                                    .font(.system(size: 11, design: .monospaced))
                                    .foregroundStyle(.orange)
                                    .padding(8)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                                    .background(Color.orange.opacity(0.10), in: RoundedRectangle(cornerRadius: 7))
                            }
                            ForEach(srv.services) { svc in
                                HStack(spacing: 8) {
                                    Image(systemName: svc.healthy ? "checkmark.circle.fill" : "xmark.circle.fill")
                                        .foregroundStyle(svc.healthy ? .green : .red)
                                    VStack(alignment: .leading, spacing: 2) {
                                        Text("\(svc.label) (\(svc.name))")
                                            .font(.system(size: 12, weight: .medium))
                                        Text("\(svc.status) · \(svc.image)")
                                            .font(.system(size: 10.5, design: .monospaced))
                                            .foregroundStyle(.secondary)
                                            .lineLimit(1)
                                    }
                                    Spacer()
                                    Button("日志") {
                                        selectedLogContainer = svc.name
                                        betaLogsLoading = true
                                        Task {
                                            betaLogsText = await store.fetchServerLogs(serverID: srv.id, container: svc.name, lines: 80)
                                            betaLogsLoading = false
                                        }
                                    }
                                    .buttonStyle(.bordered)
                                    .controlSize(.mini)
                                    .disabled(betaLogsLoading)
                                }
                                .padding(9)
                                .background(Color.white.opacity(0.05), in: RoundedRectangle(cornerRadius: 8))
                            }
                        }

                        // Rollback section (only when allow_rollback is enabled on this server)
                        if srv.allow_rollback == true {
                            let isReleaseSrv = srv.id == "release"
                            VStack(alignment: .leading, spacing: 8) {
                                HStack {
                                    Text(isReleaseSrv ? "生产一键回滚历史镜像（含健康检查）" : "一键回滚历史版本（约 10 秒）")
                                        .font(.system(size: 12, weight: .semibold))
                                        .foregroundStyle(.secondary)
                                    Spacer()
                                    if let firstPrev = rollbackList.first {
                                        Button("回滚上一版") {
                                            if isReleaseSrv {
                                                store.rollbackRelease(image: firstPrev)
                                            } else {
                                                store.rollbackBeta(image: firstPrev)
                                            }
                                            showBetaHealthSheet = false
                                        }
                                        .buttonStyle(.borderedProminent)
                                        .tint(.orange)
                                        .controlSize(.small)
                                    }
                                }
                                if rollbackList.isEmpty {
                                    Text("暂无可回滚的更早镜像。")
                                        .font(.system(size: 11.5))
                                        .foregroundStyle(.secondary)
                                } else {
                                    ForEach(rollbackList, id: \.self) { img in
                                        HStack {
                                            Text(img)
                                                .font(.system(size: 11.5, design: .monospaced))
                                                .foregroundStyle(.white.opacity(0.85))
                                            Spacer()
                                            Button("切回此版") {
                                                if isReleaseSrv {
                                                    store.rollbackRelease(image: img)
                                                } else {
                                                    store.rollbackBeta(image: img)
                                                }
                                                showBetaHealthSheet = false
                                            }
                                            .buttonStyle(.bordered)
                                            .controlSize(.mini)
                                        }
                                        .padding(.horizontal, 10)
                                        .padding(.vertical, 6)
                                        .background(Color.white.opacity(0.04), in: RoundedRectangle(cornerRadius: 7))
                                    }
                                }
                            }
                        }

                        // Live server logs preview
                        VStack(alignment: .leading, spacing: 6) {
                            let targetContainer = selectedLogContainer.isEmpty ? (srv.primary_container ?? srv.services.first?.name ?? "") : selectedLogContainer
                            HStack {
                                Text("容器日志（\(targetContainer.isEmpty ? "默认" : targetContainer)）")
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(.secondary)
                                Spacer()
                                Button(betaLogsLoading ? "拉取中..." : "拉取最新 80 行") {
                                    betaLogsLoading = true
                                    Task {
                                        betaLogsText = await store.fetchServerLogs(serverID: srv.id, container: targetContainer, lines: 80)
                                        betaLogsLoading = false
                                    }
                                }
                                .buttonStyle(.bordered)
                                .controlSize(.mini)
                                .disabled(betaLogsLoading || targetContainer.isEmpty)
                            }
                            if !betaLogsText.isEmpty {
                                Text(betaLogsText)
                                    .font(.system(size: 10, design: .monospaced))
                                    .foregroundStyle(.white.opacity(0.75))
                                    .textSelection(.enabled)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                                    .padding(8)
                                    .background(Color.black.opacity(0.35), in: RoundedRectangle(cornerRadius: 7))
                            }
                        }
                    } else {
                        ProgressView("正在体检服务器...")
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 40)
                    }
                }
                .padding(14)
            }
        }
        .frame(width: isPopover ? 540 : 640, height: 540)
        .task {
            if store.serversHealth.isEmpty {
                betaHealthRefreshing = true
                let list = await store.refreshServersHealthNow()
                if selectedServerID.isEmpty, let first = list.first {
                    selectedServerID = first.id
                }
                betaHealthRefreshing = false
            } else if selectedServerID.isEmpty, let first = store.serversHealth.first {
                selectedServerID = first.id
            }
        }
    }

    func formatDuration(_ sec: Int) -> String {
        if sec < 60 { return "\(sec)s" }
        return "\(sec / 60)m \(sec % 60)s"
    }

    func formatTokens(_ n: Int64) -> String {
        if n >= 1_000_000 { return String(format: "%.1fM", Double(n) / 1_000_000) }
        if n >= 1_000 { return String(format: "%.1fK", Double(n) / 1_000) }
        return "\(n)"
    }
}

struct ReleaseDeploySheetView: View {
    @ObservedObject var store: BotStore
    var onDeployStarted: () -> Void
    var onClose: () -> Void

    @State private var preview: ReleasePreview?
    @State private var loading = true
    @State private var deployAPI = true
    @State private var deployRealtime = false
    @State private var deployEdge = false
    @State private var backupDB = true
    @State private var sqlAcked = false
    @State private var prodAcked = false

    private var selectedServices: [String] {
        var list: [String] = []
        if deployAPI { list.append("api") }
        if deployRealtime { list.append("realtime") }
        if deployEdge { list.append("edge-rpc") }
        return list
    }

    private var canDeploy: Bool {
        guard let p = preview, p.ok, p.deploy_script_exists, !p.deploy_running else { return false }
        if selectedServices.isEmpty { return false }
        if !p.sql_files.isEmpty && !sqlAcked { return false }
        return prodAcked
    }

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Label("生产环境发布确认（Release）", systemImage: "flame.fill")
                    .font(.system(size: 14, weight: .bold))
                    .foregroundStyle(.orange)
                Spacer()
                Button("刷新预检") {
                    Task { await loadPreview() }
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .disabled(loading)
                Button("取消") { onClose() }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
            }
            .padding(14)

            Divider().opacity(0.2)

            if loading {
                VStack(spacing: 10) {
                    ProgressView()
                    Text("正在拉取 origin/release 并比对生产主机当前版本...")
                        .font(.system(size: 12))
                        .foregroundStyle(.secondary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if let p = preview {
                if !p.ok {
                    VStack(spacing: 10) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.system(size: 26))
                            .foregroundStyle(.red)
                        Text(p.error ?? "预检失败")
                            .font(.system(size: 12.5))
                            .foregroundStyle(.red.opacity(0.9))
                            .multilineTextAlignment(.center)
                    }
                    .padding(24)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else {
                    ScrollView {
                        VStack(alignment: .leading, spacing: 14) {
                            // Version summary card
                            VStack(alignment: .leading, spacing: 6) {
                                HStack {
                                    Text("目标主机：\(p.host) · 分支：origin/\(p.branch)")
                                        .font(.system(size: 11.5, weight: .semibold, design: .monospaced))
                                        .foregroundStyle(.orange)
                                    Spacer()
                                    if p.already_up_to_date {
                                        Text("线上已是最新提交")
                                            .font(.system(size: 10.5, weight: .semibold))
                                            .foregroundStyle(.green)
                                            .padding(.horizontal, 7)
                                            .padding(.vertical, 2)
                                            .background(Color.green.opacity(0.16), in: Capsule())
                                    }
                                }
                                Text("当前线上 API：\(p.current_api_image.isEmpty ? "未知" : p.current_api_image)")
                                    .font(.system(size: 11, design: .monospaced))
                                    .foregroundStyle(.secondary)
                                Text("即将发布版本：\(p.target_summary)")
                                    .font(.system(size: 12, weight: .medium))
                                    .foregroundStyle(.white.opacity(0.92))
                            }
                            .padding(11)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(Color.white.opacity(0.05), in: RoundedRectangle(cornerRadius: 9))

                            // SQL warning banner
                            if !p.sql_files.isEmpty {
                                VStack(alignment: .leading, spacing: 6) {
                                    Label("检测到 \(p.sql_files.count) 个 SQL 文件变更（脚本不会自动执行生产 DDL）", systemImage: "exclamationmark.triangle.fill")
                                        .font(.system(size: 12, weight: .semibold))
                                        .foregroundStyle(.red)
                                    ForEach(p.sql_files, id: \.self) { f in
                                        Text("• \(f)")
                                            .font(.system(size: 11, design: .monospaced))
                                            .foregroundStyle(.white.opacity(0.85))
                                    }
                                    Toggle("我已确认生产数据库 SQL 迁移已人工执行完毕或无需执行", isOn: $sqlAcked)
                                        .font(.system(size: 11.5, weight: .medium))
                                        .padding(.top, 2)
                                }
                                .padding(11)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(Color.red.opacity(0.12), in: RoundedRectangle(cornerRadius: 9))
                                .overlay(RoundedRectangle(cornerRadius: 9).strokeBorder(Color.red.opacity(0.45), lineWidth: 0.9))
                            }

                            // Service selection
                            VStack(alignment: .leading, spacing: 8) {
                                Text("选择本次要构建并切换的生产服务（仅重启所选容器，不动数据库/Redis/MQTT）")
                                    .font(.system(size: 11.5, weight: .semibold))
                                    .foregroundStyle(.secondary)
                                Toggle("Java 云端主服务 (api · koklam-production-api-1)" + (p.has_java_changes ? "  [有变更]" : ""), isOn: $deployAPI)
                                    .font(.system(size: 12))
                                Toggle("Go 实时网关 (realtime · koklam-production-realtime-1)" + (p.has_realtime_changes ? "  [有变更]" : ""), isOn: $deployRealtime)
                                    .font(.system(size: 12))
                                Toggle("Go 收银网关 (edge-rpc · koklam-production-edge-rpc-1)" + (p.has_edge_changes ? "  [有变更]" : ""), isOn: $deployEdge)
                                    .font(.system(size: 12))
                                Divider().opacity(0.2)
                                Toggle("发布前自动执行生产 PostgreSQL 备份（backup-postgres.sh）", isOn: $backupDB)
                                    .font(.system(size: 12))
                            }
                            .padding(11)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(Color.white.opacity(0.05), in: RoundedRectangle(cornerRadius: 9))

                            // Commits list
                            if !p.commits.isEmpty {
                                VStack(alignment: .leading, spacing: 6) {
                                    Text("包含提交（\(p.commits.count)）")
                                        .font(.system(size: 11.5, weight: .semibold))
                                        .foregroundStyle(.secondary)
                                    ForEach(p.commits) { c in
                                        HStack(alignment: .top, spacing: 8) {
                                            Text(c.sha)
                                                .font(.system(size: 11, design: .monospaced))
                                                .foregroundStyle(.cyan)
                                            Text(c.subject)
                                                .font(.system(size: 11.5))
                                                .foregroundStyle(.white.opacity(0.88))
                                                .lineLimit(2)
                                            Spacer()
                                            Text(c.date)
                                                .font(.system(size: 10.5, design: .monospaced))
                                                .foregroundStyle(.secondary)
                                        }
                                    }
                                }
                                .padding(11)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(Color.white.opacity(0.04), in: RoundedRectangle(cornerRadius: 9))
                            }

                            // Final explicit production acknowledgement
                            Toggle("我确认将 origin/release (\(p.target_sha9)) 发布到生产服务器 \(p.host)（健康检查异常时将自动回滚）", isOn: $prodAcked)
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(.orange)
                                .padding(10)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(Color.orange.opacity(0.10), in: RoundedRectangle(cornerRadius: 9))
                                .overlay(RoundedRectangle(cornerRadius: 9).strokeBorder(Color.orange.opacity(0.4), lineWidth: 0.9))
                        }
                        .padding(14)
                    }

                    Divider().opacity(0.2)

                    HStack {
                        if p.deploy_running {
                            Text("⚠️ 已有生产发布正在运行，请先等待完成")
                                .font(.system(size: 11.5))
                                .foregroundStyle(.orange)
                        } else if !p.deploy_script_exists {
                            Text("⚠️ 缺少 ~/.koklam-pr-bot/scripts/deploy-koklam-release.sh")
                                .font(.system(size: 11.5))
                                .foregroundStyle(.red)
                        } else {
                            Text("将发布：\(selectedServices.isEmpty ? "未选择" : selectedServices.joined(separator: ", "))")
                                .font(.system(size: 11.5, design: .monospaced))
                                .foregroundStyle(.secondary)
                        }
                        Spacer()
                        Button("🚀 确认发布生产") {
                            store.deployRelease(
                                expectedSHA: p.target_sha,
                                services: selectedServices,
                                backupDB: backupDB
                            )
                            onDeployStarted()
                        }
                        .buttonStyle(.borderedProminent)
                        .tint(.orange)
                        .controlSize(.regular)
                        .disabled(!canDeploy)
                    }
                    .padding(14)
                }
            }
        }
        .frame(width: 620, height: 560)
        .task {
            await loadPreview()
        }
    }

    private func loadPreview() async {
        loading = true
        sqlAcked = false
        prodAcked = false
        let res = await store.fetchReleasePreview()
        preview = res
        if let p = res, p.ok {
            deployAPI = p.has_java_changes || (!p.has_realtime_changes && !p.has_edge_changes)
            deployRealtime = p.has_realtime_changes
            deployEdge = p.has_edge_changes
        }
        loading = false
    }
}
