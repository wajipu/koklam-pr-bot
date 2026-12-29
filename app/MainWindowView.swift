import SwiftUI
import AppKit
import UserNotifications

// MARK: - Orca-Style Unified Stream Desktop Window

struct MainStreamWindowView: View {
    @ObservedObject var store: BotStore
    var isPopover: Bool = true
    var onPopOut: (() -> Void)? = nil
    enum StreamSegment: String, CaseIterable, Identifiable {
        case running = "进行中"
        case timeline = "动态"
        case history = "评审记录"
        var id: String { rawValue }
    }

    enum OpenPRFilter: String, CaseIterable, Identifiable {
        case ready = "正式 PR"
        case draft = "草稿 Draft"
        case all = "全部"
        var id: String { rawValue }
    }

    @State private var inputText = ""
    @State var selectedSegment: StreamSegment = .running
    @State var selectedOpenPRFilter: OpenPRFilter = .all
    @State private var selectedTimelineDay: String = "ALL"
    @State var selectedHistoryDay: String = "ALL"
    @State private var expandedIDs: Set<String> = []
    @State var showOpenPRsSheet = false
    @State var showLogsSheet = false
    @State var showSettings = false
    @State var showDigestSheet = false
    @State var showBetaHealthSheet = false
    @State var showReleaseDeploySheet = false
    @State var selectedServerID: String = ""
    @State var selectedLogContainer: String = ""
    @State var digestMarkdown = ""
    @State var digestLoading = false
    @State var betaLogsText = ""
    @State var betaLogsLoading = false
    @State var betaHealthRefreshing = false
    @State private var showAllChat = false
    @State private var timelinePage = 0
    @State private var historyPage = 0

    private let timelinePageSize = 10
    private let historyPageSize = 12

    private let bgColor = Color(red: 0.082, green: 0.090, blue: 0.110)
    private let cardColor = Color(red: 0.118, green: 0.129, blue: 0.157)
    private let bubbleColor = Color(red: 0.153, green: 0.165, blue: 0.196)

    var body: some View {
        ZStack {
            bgColor.ignoresSafeArea()

            VStack(spacing: 0) {
                topBar
                Divider().overlay(Color.white.opacity(0.07))

                if store.connected {
                    segmentBar
                    Divider().overlay(Color.white.opacity(0.07))
                    streamBody
                    Divider().overlay(Color.white.opacity(0.07))
                    bottomComposer
                } else {
                    disconnectedView
                }
            }
        }
        .preferredColorScheme(.dark)
        .frame(
            minWidth: isPopover ? 680 : 760,
            idealWidth: isPopover ? 700 : 940,
            minHeight: isPopover ? 620 : 540,
            idealHeight: isPopover ? 660 : 700
        )
        .overlay(alignment: .top) {
            if let msg = store.toastMessage {
                Text(msg)
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(.white)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 7)
                    .background(Color(red: 0.16, green: 0.18, blue: 0.22), in: Capsule())
                    .overlay(Capsule().strokeBorder(Color.white.opacity(0.16), lineWidth: 0.8))
                    .shadow(color: .black.opacity(0.35), radius: 10, y: 4)
                    .padding(.top, 56)
            }
        }
        .sheet(isPresented: $showSettings) {
            SettingsSheetView(store: store) { showSettings = false }
        }
        .sheet(isPresented: $showOpenPRsSheet) {
            openPRsSheetView
        }
        .sheet(isPresented: $showLogsSheet) {
            logsSheetView
        }
        .sheet(isPresented: $showDigestSheet) {
            dailyDigestSheetView
        }
        .sheet(isPresented: $showBetaHealthSheet) {
            betaHealthSheetView
        }
        .sheet(isPresented: $showReleaseDeploySheet) {
            ReleaseDeploySheetView(store: store) {
                showReleaseDeploySheet = false
                selectedSegment = .running
            } onClose: {
                showReleaseDeploySheet = false
            }
        }
    }

    // MARK: - Top Bar (Orca centered pill + clean controls)

    private var topBar: some View {
        HStack(spacing: 8) {
            // Left: Logo + title + live status dot
            HStack(spacing: 7) {
                Image(nsImage: NSApp.applicationIconImage)
                    .resizable()
                    .interpolation(.high)
                    .frame(width: 19, height: 19)
                    .clipShape(RoundedRectangle(cornerRadius: 5, style: .continuous))
                Text("PR 评审")
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(.white.opacity(0.95))
                    .lineLimit(1)
                    .fixedSize()
            }

            HStack(spacing: 5) {
                Circle()
                    .fill(statusDotColor)
                    .frame(width: 6.5, height: 6.5)
                Text(statusShortText)
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(.white.opacity(0.72))
                    .lineLimit(1)
                    .fixedSize()
            }
            .padding(.horizontal, 8)
            .padding(.vertical, 4)
            .background(Color.white.opacity(0.06), in: Capsule())

            Button {
                showOpenPRsSheet = true
            } label: {
                HStack(spacing: 4) {
                    Image(systemName: "arrow.triangle.pull")
                        .font(.system(size: 10))
                    Text("Open PR (\(store.openPRs.count))")
                        .font(.system(size: 11, weight: .medium))
                        .lineLimit(1)
                        .fixedSize()
                }
                .foregroundStyle(.white.opacity(0.86))
                .padding(.horizontal, 9)
                .padding(.vertical, 4)
                .background(Color.white.opacity(0.06), in: Capsule())
                .overlay(Capsule().strokeBorder(Color.white.opacity(0.09), lineWidth: 0.7))
            }
            .buttonStyle(.plain)

            if store.serversHealth.isEmpty {
                Button {
                    selectedServerID = "beta"
                    showBetaHealthSheet = true
                } label: {
                    let bh = store.betaHealth
                    let dotCol: Color = {
                        guard let bh = bh else { return .gray }
                        if !bh.reachable { return .orange }
                        return bh.all_healthy ? .green : .red
                    }()
                    HStack(spacing: 4) {
                        Circle().fill(dotCol).frame(width: 6, height: 6)
                        Text("Beta")
                            .font(.system(size: 11, weight: .medium))
                            .lineLimit(1)
                            .fixedSize()
                    }
                    .foregroundStyle(.white.opacity(0.86))
                    .padding(.horizontal, 8)
                    .padding(.vertical, 4)
                    .background(Color.white.opacity(0.06), in: Capsule())
                    .overlay(Capsule().strokeBorder(dotCol.opacity(0.32), lineWidth: 0.7))
                }
                .buttonStyle(.plain)
                .help("服务器状态、日志与运维")
            } else {
                ForEach(store.serversHealth) { srv in
                    Button {
                        selectedServerID = srv.id
                        selectedLogContainer = srv.primary_container ?? srv.services.first?.name ?? ""
                        betaLogsText = ""
                        showBetaHealthSheet = true
                    } label: {
                        let dotCol: Color = !srv.reachable ? .orange : (srv.all_healthy ? .green : .red)
                        HStack(spacing: 4) {
                            Circle().fill(dotCol).frame(width: 6, height: 6)
                            Text(srv.name)
                                .font(.system(size: 11, weight: .medium))
                                .lineLimit(1)
                                .fixedSize()
                        }
                        .foregroundStyle(.white.opacity(0.86))
                        .padding(.horizontal, 8)
                        .padding(.vertical, 4)
                        .background(Color.white.opacity(0.06), in: Capsule())
                        .overlay(Capsule().strokeBorder(dotCol.opacity(0.32), lineWidth: 0.7))
                    }
                    .buttonStyle(.plain)
                    .help("\(srv.name) (\(srv.ssh_host)) 状态与日志")
                }
            }

            Spacer(minLength: 8)

            // Right: concise primary controls + overflow menu
            if let latest = store.latestVersion {
                Button {
                    store.openUpdateOrCheck()
                } label: {
                    Text("↑ \(latest)")
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(.green)
                        .lineLimit(1)
                        .fixedSize()
                        .padding(.horizontal, 7)
                        .padding(.vertical, 4)
                        .background(Color.green.opacity(0.15), in: Capsule())
                }
                .buttonStyle(.plain)
            }

            iconBtn("arrow.clockwise", help: "立即扫描") { store.triggerScan() }
            iconBtn(store.paused ? "play.fill" : "pause.fill", help: store.paused ? "恢复轮询" : "暂停轮询") {
                store.togglePause()
            }
            iconBtn("gearshape", help: "设置") { showSettings = true }

            Menu {
                Button { showDigestSheet = true } label: {
                    Label("今日变更与提测汇总", systemImage: "doc.on.clipboard")
                }
                Button { showBetaHealthSheet = true } label: {
                    Label("Beta 体检与一键回滚", systemImage: "stethoscope")
                }
                Divider()
                Button { store.triggerPOSBuild() } label: {
                    Label("一键打包收银机 APK", systemImage: "shippingbox")
                }
                Button {
                    if let u = URL(string: "https://github.com/koklam-saas/kservice/releases") {
                        NSWorkspace.shared.open(u)
                    }
                } label: {
                    Label("打开收银机 Releases", systemImage: "arrow.down.circle")
                }
                Divider()
                Button { showLogsSheet = true } label: {
                    Label("查看运行日志", systemImage: "terminal")
                }
                Button { store.sendTestNotification() } label: {
                    Label("发送测试通知", systemImage: "bell")
                }
                if let popOut = onPopOut {
                    Button { popOut() } label: {
                        Label("弹出独立大窗口", systemImage: "arrow.up.left.and.arrow.down.right")
                    }
                }
                Divider()
                Button(role: .destructive) { NSApp.terminate(nil) } label: {
                    Label("退出 KoKLam PR Bot", systemImage: "power")
                }
            } label: {
                Image(systemName: "ellipsis")
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(.white.opacity(0.72))
                    .frame(width: 26, height: 26)
                    .background(Color.white.opacity(0.05), in: RoundedRectangle(cornerRadius: 7, style: .continuous))
            }
            .menuStyle(.borderlessButton)
            .menuIndicator(.hidden)
            .frame(width: 26, height: 26)
            .help("更多")
        }
        .padding(.horizontal, isPopover ? 14 : 18)
        .frame(height: 46)
    }

    private func iconBtn(_ name: String, help: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: name)
                .font(.system(size: 12.5))
                .foregroundStyle(.white.opacity(0.68))
                .frame(width: 26, height: 26)
                .background(Color.white.opacity(0.05), in: RoundedRectangle(cornerRadius: 7, style: .continuous))
        }
        .buttonStyle(.plain)
        .help(help)
    }

    private var statusDotColor: Color {
        if !store.connected { return .red }
        if store.paused { return .yellow }
        if !store.activeTasks.isEmpty { return .orange }
        return .green
    }

    private var statusShortText: String {
        if !store.connected { return "未连接" }
        if store.paused { return "已暂停" }
        if !store.activeTasks.isEmpty { return "评审中 \(store.activeTasks.count)/\(store.concurrency)" }
        if let s = store.nextScanInSec { return "待命 · \(s)s" }
        return "待命"
    }

    // MARK: - Segmented Control Bar

    private var segmentBar: some View {
        let activeBadge = store.activeTasks.count + store.pendingQueue.count + store.pendingDecisions.count
        return HStack(spacing: 6) {
            ForEach(StreamSegment.allCases) { seg in
                let isSelected = selectedSegment == seg
                let badgeCount: Int = {
                    switch seg {
                    case .running: return activeBadge
                    case .timeline: return store.timelineEvents.count
                    case .history: return store.history.count
                    }
                }()
                Button {
                    withAnimation(.easeInOut(duration: 0.14)) {
                        selectedSegment = seg
                    }
                } label: {
                    HStack(spacing: 5) {
                        Text(seg.rawValue)
                            .font(.system(size: 12, weight: isSelected ? .semibold : .medium))
                        if badgeCount > 0 {
                            Text("\(badgeCount)")
                                .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                                .padding(.horizontal, 5)
                                .padding(.vertical, 1)
                                .background(
                                    (seg == .running && activeBadge > 0)
                                        ? Color.orange.opacity(isSelected ? 0.35 : 0.22)
                                        : Color.white.opacity(isSelected ? 0.14 : 0.07),
                                    in: Capsule()
                                )
                                .foregroundStyle((seg == .running && activeBadge > 0) ? Color.orange : .white.opacity(isSelected ? 0.9 : 0.55))
                        }
                    }
                    .foregroundStyle(.white.opacity(isSelected ? 0.95 : 0.52))
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 6)
                    .background(
                        isSelected ? Color.white.opacity(0.11) : Color.clear,
                        in: RoundedRectangle(cornerRadius: 7, style: .continuous)
                    )
                }
                .buttonStyle(.plain)
            }
        }
        .padding(3)
        .background(Color.white.opacity(0.045), in: RoundedRectangle(cornerRadius: 9, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 9, style: .continuous).strokeBorder(Color.white.opacity(0.07), lineWidth: 0.7))
        .padding(.horizontal, isPopover ? 16 : 24)
        .padding(.vertical, 8)
    }

    // MARK: - Unified Orca Stream Body

    private var streamBody: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                switch selectedSegment {
                case .running:
                    runningSegmentBody
                case .timeline:
                    timelineSegmentBody
                case .history:
                    historySegmentBody
                }
            }
            .frame(maxWidth: 780, alignment: .leading)
            .padding(.horizontal, isPopover ? 16 : 28)
            .padding(.vertical, 14)
            .frame(maxWidth: .infinity)
        }
    }

    @ViewBuilder
    private var runningSegmentBody: some View {
        let runningPRKeys: Set<String> = Set(
            store.activeTasks.map { "\($0.repo)#\($0.number)" } +
            store.pendingQueue.map { "\($0.repo)#\($0.number)" }
        )
        let activeResolvedDecisions = store.resolvedDecisions.filter { r in
            runningPRKeys.contains("\(r.repo)#\(r.number)")
        }

        // 1. Active & Queued Work Block
        if !store.activeTasks.isEmpty || !store.pendingQueue.isEmpty {
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 8) {
                    Image(nsImage: NSApp.applicationIconImage)
                        .resizable()
                        .frame(width: 20, height: 20)
                        .clipShape(RoundedRectangle(cornerRadius: 5, style: .continuous))
                    let maxElapsed = store.activeTasks.map(\.elapsed_sec).max() ?? 0
                    Text("工作中 · \(store.activeTasks.count) 个任务 · \(formatDuration(maxElapsed))")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(.white.opacity(0.7))
                    Spacer()
                }
                Divider().overlay(Color.white.opacity(0.08))

                ForEach(store.activeTasks) { t in
                    activeTaskRow(t)
                }

                ForEach(store.pendingQueue) { q in
                    HStack(spacing: 8) {
                        Image(systemName: "clock")
                            .font(.system(size: 11.5))
                            .foregroundStyle(.white.opacity(0.4))
                        Text("Queued")
                            .font(.system(size: 12.5, weight: .medium))
                            .foregroundStyle(.white.opacity(0.55))
                        Text("PR 评审")
                            .font(.system(size: 12.5, weight: .semibold))
                            .foregroundStyle(.white.opacity(0.75))
                        Text("\(q.displayRepo)#\(q.number) · \(q.title)")
                            .font(.system(size: 12.5))
                            .foregroundStyle(.white.opacity(0.5))
                            .lineLimit(1)
                        Spacer()
                    }
                    .padding(.vertical, 2)
                }
            }
        }

        // 2. Inline Pending Decisions
        if !store.pendingDecisions.isEmpty {
            VStack(alignment: .leading, spacing: 14) {
                ForEach(store.pendingDecisions) { dec in
                    inlineDecisionCard(dec)
                }
            }
        }

        // 3. Active Resolved Decisions (disappear once session ends)
        if !activeResolvedDecisions.isEmpty {
            VStack(alignment: .leading, spacing: 8) {
                ForEach(activeResolvedDecisions.prefix(6)) { r in
                    HStack {
                        Spacer(minLength: 120)
                        VStack(alignment: .trailing, spacing: 4) {
                            taskPill("\(r.displayRepo)#\(r.number) · \(r.title)", dotColor: .yellow)
                            Text(r.reply_text)
                                .font(.system(size: 12.5))
                                .foregroundStyle(.white.opacity(0.9))
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 8)
                        .background(bubbleColor, in: RoundedRectangle(cornerRadius: 11, style: .continuous))
                        .overlay(RoundedRectangle(cornerRadius: 11, style: .continuous).strokeBorder(Color.white.opacity(0.08), lineWidth: 0.7))
                    }
                }
            }
        }

        // 4. Recent Chat Command Bubbles (auto-hide old bubbles after 90s; expandable on demand)
        if !store.chatMessages.isEmpty {
            let allChat = Array(store.chatMessages.suffix(30))
            let recentCutoff = Date().addingTimeInterval(-90)
            let isoFmt = ISO8601DateFormatter()
            let freshChat = allChat.filter { msg in
                if let dt = isoFmt.date(from: msg.at) {
                    return dt >= recentCutoff
                }
                return false
            }
            let visibleChat = showAllChat ? allChat : Array(freshChat.suffix(2))
            if !visibleChat.isEmpty {
                VStack(alignment: .leading, spacing: 10) {
                    ForEach(visibleChat) { msg in
                        if msg.role == "user" {
                            HStack {
                                Spacer(minLength: 100)
                                Text(msg.text)
                                    .font(.system(size: 13))
                                    .foregroundStyle(.white.opacity(0.92))
                                    .padding(.horizontal, 14)
                                    .padding(.vertical, 8)
                                    .background(bubbleColor, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                                    .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(Color.white.opacity(0.08), lineWidth: 0.7))
                            }
                        } else {
                            HStack(alignment: .top, spacing: 10) {
                                Image(nsImage: NSApp.applicationIconImage)
                                    .resizable()
                                    .frame(width: 20, height: 20)
                                    .clipShape(RoundedRectangle(cornerRadius: 5, style: .continuous))
                                    .padding(.top, 1)
                                VStack(alignment: .leading, spacing: 4) {
                                    if let badge = msg.badge, !badge.isEmpty {
                                        taskPill(badge, dotColor: .cyan)
                                    }
                                    markdownText(msg.text)
                                        .font(.system(size: 13))
                                        .foregroundStyle(.white.opacity(0.86))
                                        .textSelection(.enabled)
                                }
                                Spacer()
                            }
                        }
                    }
                }
            }
        }

        // 5. Idle Summary when no active tasks & no pending decisions
        if store.activeTasks.isEmpty && store.pendingQueue.isEmpty && store.pendingDecisions.isEmpty {
            let todayKey = todayDayKey()
            let todayItems = store.history.filter { dayKey(from: $0.finished_at) == todayKey }
            let todayMerged = todayItems.filter { ($0.merged ?? false) || $0.outcome == "merged" }.count
            VStack(spacing: 10) {
                Image(nsImage: NSApp.applicationIconImage)
                    .resizable()
                    .frame(width: 36, height: 36)
                    .clipShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
                    .opacity(0.82)
                Text("当前无进行中任务")
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(.white.opacity(0.85))
                Text("监听中 \(store.openPRs.count) 个 Open PR · 今日已审 \(todayItems.count) 次（合并 \(todayMerged)）")
                    .font(.system(size: 12))
                    .foregroundStyle(.white.opacity(0.48))
                if !store.chatMessages.isEmpty {
                    Button {
                        withAnimation(.easeInOut(duration: 0.15)) {
                            showAllChat.toggle()
                        }
                    } label: {
                        HStack(spacing: 4) {
                            Image(systemName: showAllChat ? "chevron.up" : "clock.arrow.circlepath")
                                .font(.system(size: 10))
                            Text(showAllChat ? "收起历史指令" : "历史指令记录（\(min(store.chatMessages.count, 30))）")
                                .font(.system(size: 11, weight: .medium))
                        }
                        .foregroundStyle(.white.opacity(0.45))
                        .padding(.horizontal, 10)
                        .padding(.vertical, 4)
                        .background(Color.white.opacity(0.05), in: Capsule())
                    }
                    .buttonStyle(.plain)
                    .padding(.top, 4)
                }
            }
            .frame(maxWidth: .infinity)
            .padding(.vertical, 52)
        }
    }

    @ViewBuilder
    private var timelineSegmentBody: some View {
        let orderedEvents = Array(store.timelineEvents.reversed())
        if orderedEvents.isEmpty {
            emptySegmentPlaceholder(icon: "bolt.horizontal.circle", title: "暂无动态记录")
        } else {
            let dayCounts = orderedDayCounts(orderedEvents) { dayKey(from: $0.at) }
            let activeDay = (selectedTimelineDay == "ALL" || dayCounts.contains(where: { $0.day == selectedTimelineDay })) ? selectedTimelineDay : "ALL"
            let filtered = activeDay == "ALL" ? orderedEvents : orderedEvents.filter { dayKey(from: $0.at) == activeDay }
            let totalPages = max(1, (filtered.count + timelinePageSize - 1) / timelinePageSize)
            let safePage = min(max(0, timelinePage), totalPages - 1)
            let start = safePage * timelinePageSize
            let end = min(filtered.count, start + timelinePageSize)
            let pageEvents = Array(filtered[start..<end])
            let dayTotals = Dictionary(grouping: orderedEvents) { dayKey(from: $0.at) }
            let groups = groupByDayOrdered(pageEvents) { dayKey(from: $0.at) }

            VStack(alignment: .leading, spacing: 10) {
                dayFilterStrip(
                    dayCounts: dayCounts,
                    totalCount: orderedEvents.count,
                    selectedDay: activeDay
                ) { picked in
                    selectedTimelineDay = picked
                    timelinePage = 0
                }

                HStack(spacing: 8) {
                    Text(activeDay == "ALL" ? "全部动态 · 共 \(filtered.count) 条" : "\(dayDisplayTitle(for: activeDay)) · 共 \(filtered.count) 条")
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(.white.opacity(0.55))
                    Spacer()
                    if totalPages > 1 {
                        paginationBar(
                            page: safePage,
                            totalPages: totalPages,
                            onPrev: { timelinePage = max(0, safePage - 1) },
                            onNext: { timelinePage = min(totalPages - 1, safePage + 1) }
                        )
                    }
                }
                Divider().overlay(Color.white.opacity(0.07))

                ForEach(groups, id: \.day) { grp in
                    if activeDay == "ALL" {
                        let dayTotal = dayTotals[grp.day]?.count ?? grp.items.count
                        daySectionHeader(day: grp.day, statsText: "共 \(dayTotal) 条动态")
                    }
                    ForEach(grp.items) { ev in
                        timelineEventRow(ev)
                    }
                }
            }
        }
    }

    @ViewBuilder
    private var historySegmentBody: some View {
        if store.history.isEmpty {
            emptySegmentPlaceholder(icon: "doc.text.magnifyingglass", title: "暂无评审记录")
        } else {
            let dayCounts = orderedDayCounts(store.history) { dayKey(from: $0.finished_at) }
            let activeDay = (selectedHistoryDay == "ALL" || dayCounts.contains(where: { $0.day == selectedHistoryDay })) ? selectedHistoryDay : "ALL"
            let filtered = activeDay == "ALL" ? store.history : store.history.filter { dayKey(from: $0.finished_at) == activeDay }
            let totalPages = max(1, (filtered.count + historyPageSize - 1) / historyPageSize)
            let safePage = min(max(0, historyPage), totalPages - 1)
            let start = safePage * historyPageSize
            let end = min(filtered.count, start + historyPageSize)
            let pageHistory = Array(filtered[start..<end])
            let dayTotals = Dictionary(grouping: store.history) { dayKey(from: $0.finished_at) }
            let groups = groupByDayOrdered(pageHistory) { dayKey(from: $0.finished_at) }
            let mergedCnt = filtered.filter { ($0.merged ?? false) || $0.outcome == "merged" }.count
            let passCnt = filtered.filter { !($0.merged ?? false) && $0.verdict == "PASS" }.count
            let changeCnt = filtered.filter { $0.verdict == "CHANGES_REQUESTED" || $0.verdict == "NEEDS_DECISION" }.count

            VStack(alignment: .leading, spacing: 10) {
                dayFilterStrip(
                    dayCounts: dayCounts,
                    totalCount: store.history.count,
                    selectedDay: activeDay
                ) { picked in
                    selectedHistoryDay = picked
                    historyPage = 0
                }

                HStack(spacing: 8) {
                    Text(buildHistoryDayStats(total: filtered.count, merged: mergedCnt, passed: passCnt, changes: changeCnt))
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(.white.opacity(0.6))
                    Spacer()
                    Button {
                        showDigestSheet = true
                    } label: {
                        HStack(spacing: 4) {
                            Image(systemName: "doc.on.clipboard")
                                .font(.system(size: 10))
                            Text("今日汇总")
                                .font(.system(size: 11, weight: .medium))
                        }
                        .foregroundStyle(.cyan.opacity(0.9))
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3.5)
                        .background(Color.cyan.opacity(0.14), in: Capsule())
                    }
                    .buttonStyle(.plain)
                    if totalPages > 1 {
                        paginationBar(
                            page: safePage,
                            totalPages: totalPages,
                            onPrev: { historyPage = max(0, safePage - 1) },
                            onNext: { historyPage = min(totalPages - 1, safePage + 1) }
                        )
                    }
                }
                Divider().overlay(Color.white.opacity(0.07))

                ForEach(groups, id: \.day) { grp in
                    if activeDay == "ALL" {
                        let fullDayItems = dayTotals[grp.day] ?? grp.items
                        let dMerged = fullDayItems.filter { ($0.merged ?? false) || $0.outcome == "merged" }.count
                        let dPass = fullDayItems.filter { !($0.merged ?? false) && $0.verdict == "PASS" }.count
                        let dChange = fullDayItems.filter { $0.verdict == "CHANGES_REQUESTED" || $0.verdict == "NEEDS_DECISION" }.count
                        daySectionHeader(day: grp.day, statsText: buildHistoryDayStats(total: fullDayItems.count, merged: dMerged, passed: dPass, changes: dChange))
                    }
                    ForEach(grp.items) { item in
                        historyStreamRow(item)
                    }
                }
            }
        }
    }

    private func emptySegmentPlaceholder(icon: String, title: String) -> some View {
        VStack(spacing: 8) {
            Image(systemName: icon)
                .font(.system(size: 24))
                .foregroundStyle(.white.opacity(0.28))
            Text(title)
                .font(.system(size: 13))
                .foregroundStyle(.white.opacity(0.45))
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 64)
    }

    private func todayDayKey() -> String {
        let df = DateFormatter()
        df.dateFormat = "yyyy-MM-dd"
        df.locale = Locale(identifier: "en_US_POSIX")
        return df.string(from: Date())
    }

    private func orderedDayCounts<T>(_ items: [T], keyFor: (T) -> String) -> [(day: String, count: Int)] {
        var order: [String] = []
        var counts: [String: Int] = [:]
        for it in items {
            let k = keyFor(it)
            if counts[k] == nil { order.append(k) }
            counts[k, default: 0] += 1
        }
        return order.map { ($0, counts[$0] ?? 0) }
    }

    private func dayFilterStrip(dayCounts: [(day: String, count: Int)], totalCount: Int, selectedDay: String, onSelect: @escaping (String) -> Void) -> some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                dayChip(label: "全部", count: totalCount, active: selectedDay == "ALL") {
                    onSelect("ALL")
                }
                ForEach(dayCounts, id: \.day) { item in
                    dayChip(label: dayDisplayTitle(for: item.day), count: item.count, active: selectedDay == item.day) {
                        onSelect(item.day)
                    }
                }
            }
        }
    }

    private func dayChip(label: String, count: Int, active: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack(spacing: 4) {
                Text(label)
                    .font(.system(size: 11, weight: active ? .semibold : .medium))
                Text("\(count)")
                    .font(.system(size: 10, design: .monospaced))
                    .foregroundStyle(.white.opacity(active ? 0.85 : 0.45))
            }
            .foregroundStyle(.white.opacity(active ? 0.95 : 0.6))
            .padding(.horizontal, 9)
            .padding(.vertical, 4)
            .background(active ? Color.cyan.opacity(0.22) : Color.white.opacity(0.055), in: Capsule())
            .overlay(Capsule().strokeBorder(active ? Color.cyan.opacity(0.45) : Color.white.opacity(0.07), lineWidth: 0.7))
        }
        .buttonStyle(.plain)
    }

    // MARK: - Stream Row Components

    private struct DayGroup<T> {
        let day: String
        let items: [T]
    }

    private func dayKey(from iso: String) -> String {
        let trimmed = iso.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.count >= 10 {
            let prefix = String(trimmed.prefix(10))
            if prefix.contains("-") { return prefix }
        }
        return "未知日期"
    }

    private func groupByDayOrdered<T>(_ items: [T], keyFor: (T) -> String) -> [DayGroup<T>] {
        var order: [String] = []
        var map: [String: [T]] = [:]
        for it in items {
            let k = keyFor(it)
            if map[k] == nil {
                order.append(k)
                map[k] = []
            }
            map[k]?.append(it)
        }
        return order.map { DayGroup(day: $0, items: map[$0] ?? []) }
    }

    private func dayDisplayTitle(for day: String) -> String {
        let df = DateFormatter()
        df.dateFormat = "yyyy-MM-dd"
        df.locale = Locale(identifier: "en_US_POSIX")
        let now = Date()
        let todayStr = df.string(from: now)
        let yesterdayStr = df.string(from: Calendar.current.date(byAdding: .day, value: -1, to: now) ?? now)
        let md = day.count >= 10 ? String(day.suffix(5)) : day
        if day == todayStr { return "今天 · \(md)" }
        if day == yesterdayStr { return "昨天 · \(md)" }
        return day
    }

    private func buildHistoryDayStats(total: Int, merged: Int, passed: Int, changes: Int) -> String {
        var parts = ["共 \(total) 次"]
        if merged > 0 { parts.append("合并 \(merged)") }
        if passed > 0 { parts.append("通过 \(passed)") }
        if changes > 0 { parts.append("待改 \(changes)") }
        return parts.joined(separator: " · ")
    }

    private func daySectionHeader(day: String, statsText: String) -> some View {
        HStack(spacing: 8) {
            Text(dayDisplayTitle(for: day))
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(.white.opacity(0.75))
                .padding(.horizontal, 8)
                .padding(.vertical, 3)
                .background(Color.white.opacity(0.07), in: Capsule())
            Text(statsText)
                .font(.system(size: 11))
                .foregroundStyle(.white.opacity(0.45))
            Rectangle()
                .fill(Color.white.opacity(0.06))
                .frame(height: 1)
        }
        .padding(.top, 4)
        .padding(.bottom, 1)
    }

    private func markdownText(_ raw: String) -> Text {
        if let attr = try? AttributedString(
            markdown: raw,
            options: .init(interpretedSyntax: .inlineOnlyPreservingWhitespace)
        ) {
            return Text(attr)
        }
        return Text(raw)
    }

    private func paginationBar(page: Int, totalPages: Int, onPrev: @escaping () -> Void, onNext: @escaping () -> Void) -> some View {
        HStack(spacing: 6) {
            Button(action: onPrev) {
                Image(systemName: "chevron.left")
                    .font(.system(size: 10, weight: .semibold))
                    .frame(width: 20, height: 20)
                    .background(Color.white.opacity(page > 0 ? 0.08 : 0.03), in: RoundedRectangle(cornerRadius: 5, style: .continuous))
            }
            .buttonStyle(.plain)
            .foregroundStyle(.white.opacity(page > 0 ? 0.85 : 0.25))
            .disabled(page <= 0)

            Text("\(page + 1) / \(totalPages)")
                .font(.system(size: 11, design: .monospaced))
                .foregroundStyle(.white.opacity(0.62))
                .frame(minWidth: 36)

            Button(action: onNext) {
                Image(systemName: "chevron.right")
                    .font(.system(size: 10, weight: .semibold))
                    .frame(width: 20, height: 20)
                    .background(Color.white.opacity(page + 1 < totalPages ? 0.08 : 0.03), in: RoundedRectangle(cornerRadius: 5, style: .continuous))
            }
            .buttonStyle(.plain)
            .foregroundStyle(.white.opacity(page + 1 < totalPages ? 0.85 : 0.25))
            .disabled(page + 1 >= totalPages)
        }
    }

    private func activeTaskRow(_ t: ActiveTask) -> some View {
        let isExp = expandedIDs.contains("act-\(t.id)")
        let isDeploy = t.id.hasPrefix("beta-deploy|")
        let isFix = !isDeploy && (t.id.hasPrefix("fix|") || t.stage.contains("修复"))
        let statusTag = isDeploy ? "Deploying" : (isFix ? "Fixing" : "Started")
        let roleLabel = isDeploy ? "Beta 部署" : (isFix ? "PR 修复" : "PR 评审")
        let accent: Color = isDeploy ? .cyan : (isFix ? .blue : .orange)
        let targetText = isDeploy ? "\(t.displayRepo) · \(t.title)" : "\(t.displayRepo)#\(t.number) · \(t.stage)"
        return VStack(alignment: .leading, spacing: 6) {
            Button {
                toggleExpand("act-\(t.id)")
            } label: {
                HStack(spacing: 7) {
                    ProgressView()
                        .controlSize(.mini)
                        .scaleEffect(0.75)
                    Text(statusTag)
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(accent.opacity(0.95))
                    Text(roleLabel)
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(.white.opacity(0.92))
                    Text(targetText)
                        .font(.system(size: 12.5))
                        .foregroundStyle(.white.opacity(0.72))
                        .lineLimit(1)
                    Image(systemName: isExp ? "chevron.down" : "chevron.right")
                        .font(.system(size: 10, weight: .medium))
                        .foregroundStyle(.white.opacity(0.4))
                    Spacer()
                    Text(formatDuration(t.elapsed_sec))
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(.white.opacity(0.55))
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            // Always-visible compact progress strip (step pills with spinner + latest live line)
            VStack(alignment: .leading, spacing: 6) {
                if let steps = t.steps, !steps.isEmpty {
                    HStack(spacing: 6) {
                        ForEach(Array(steps.enumerated()), id: \.offset) { _, st in
                            HStack(spacing: 4) {
                                if st.status == "running" {
                                    ProgressView()
                                        .controlSize(.mini)
                                        .scaleEffect(0.55)
                                        .frame(width: 10, height: 10)
                                } else {
                                    Circle()
                                        .fill(st.status == "done" ? Color.green : (st.status == "pending" ? Color.white.opacity(0.22) : Color.red))
                                        .frame(width: 5.5, height: 5.5)
                                }
                                Text(st.name)
                                    .font(.system(size: 10.5, weight: st.status == "running" ? .semibold : .regular))
                                    .foregroundStyle(.white.opacity(st.status == "running" ? 0.95 : (st.status == "pending" ? 0.38 : 0.68)))
                                if st.status == "running" && !st.detail.isEmpty {
                                    Text("· \(st.detail)")
                                        .font(.system(size: 10.5))
                                        .foregroundStyle(accent.opacity(0.8))
                                        .lineLimit(1)
                                }
                            }
                            .padding(.horizontal, 7)
                            .padding(.vertical, 3)
                            .background(Color.white.opacity(st.status == "running" ? 0.11 : 0.04), in: Capsule())
                        }
                    }
                }

                if let lines = t.live_lines, !lines.isEmpty {
                    let displayLines = isExp ? Array(lines.suffix(18)) : Array(lines.suffix(2))
                    VStack(alignment: .leading, spacing: 2) {
                        ForEach(Array(displayLines.enumerated()), id: \.offset) { _, line in
                            Text(line)
                                .font(.system(size: 10.5, design: .monospaced))
                                .foregroundStyle(.white.opacity(isExp ? 0.72 : 0.55))
                                .lineLimit(isExp ? 3 : 1)
                        }
                    }
                    .padding(.horizontal, 9)
                    .padding(.vertical, 6)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(Color.black.opacity(0.28), in: RoundedRectangle(cornerRadius: 7))
                }
            }
            .padding(.leading, 20)
        }
    }

    private func inlineDecisionCard(_ dec: DecisionItem) -> some View {
        let isExp = expandedIDs.contains("dec-\(dec.id)")
        return VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 6) {
                Image(systemName: "checklist")
                    .font(.system(size: 11.5))
                    .foregroundStyle(.white.opacity(0.5))
                Text("就")
                    .font(.system(size: 12.5))
                    .foregroundStyle(.white.opacity(0.55))
                taskPill("\(dec.displayRepo)#\(dec.number) · \(dec.title)", dotColor: .orange)
                Text("向你提问")
                    .font(.system(size: 12.5))
                    .foregroundStyle(.white.opacity(0.55))
                Spacer()
            }

            markdownText(dec.question)
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(.white.opacity(0.95))
                .textSelection(.enabled)

            if !dec.context.isEmpty {
                Button {
                    toggleExpand("dec-\(dec.id)")
                } label: {
                    HStack(spacing: 4) {
                        Text(isExp ? "收起详细评审上下文" : "查看详细评审上下文")
                            .font(.system(size: 12))
                            .foregroundStyle(.white.opacity(0.55))
                        Image(systemName: isExp ? "chevron.down" : "chevron.right")
                            .font(.system(size: 9.5))
                            .foregroundStyle(.white.opacity(0.45))
                    }
                }
                .buttonStyle(.plain)

                if isExp {
                    Text(dec.context)
                        .font(.system(size: 12))
                        .foregroundStyle(.white.opacity(0.75))
                        .textSelection(.enabled)
                        .padding(10)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(Color.black.opacity(0.25), in: RoundedRectangle(cornerRadius: 8))
                }
            }

            HStack(spacing: 8) {
                if dec.reason == "db_migration" {
                    Button("🗄️ 批准执行 Beta 迁移并合并") {
                        store.replyDecision(id: dec.id, action: "approve_migration", replyText: "批准在 Beta 库执行迁移并合并")
                    }
                    .buttonStyle(.borderedProminent)
                    .tint(.green)
                    .controlSize(.small)
                } else {
                    Button("复制修复指令") {
                        NSPasteboard.general.clearContents()
                        NSPasteboard.general.setString(dec.fixPrompt(), forType: .string)
                        store.showToast("📋 已复制修复指令，可直接粘贴给原会话")
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)

                    Button("合并 PR") {
                        store.replyDecision(id: dec.id, action: "merge", replyText: "直接合并 PR")
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                }

                Button("忽略") {
                    store.replyDecision(id: dec.id, action: "dismiss", replyText: "忽略")
                }
                .buttonStyle(.bordered)
                .controlSize(.small)

                Spacer()

                if let u = URL(string: dec.url) {
                    Button("打开 GitHub") { NSWorkspace.shared.open(u) }
                        .buttonStyle(.plain)
                        .font(.system(size: 11.5))
                        .foregroundStyle(.cyan.opacity(0.85))
                }
            }
            .padding(.top, 2)
        }
        .padding(14)
        .background(cardColor, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(Color.orange.opacity(0.32), lineWidth: 0.9))
    }

    private func timelineEventRow(_ ev: TimelineEventItem) -> some View {
        let isExp = expandedIDs.contains("ev-\(ev.id)")
        let hasDetail = !(ev.detail ?? "").isEmpty
        let isStart = ev.kind == "started" || ev.kind == "fix_started"
        let isRunningNow: Bool = {
            guard isStart else { return false }
            if ev.actor == "Beta 部署" {
                return store.activeTasks.contains { $0.id.hasPrefix("beta-deploy|") }
            }
            if ev.actor == "生产发布" {
                return store.activeTasks.contains { $0.id.hasPrefix("release-deploy|") }
            }
            if let r = ev.repo, let n = ev.number, n > 0 {
                return store.activeTasks.contains { $0.repo == r && $0.number == n }
            }
            return false
        }()
        let iconSpec: (name: String, color: Color) = {
            if ev.kind == "error" || ev.kind == "failed" || ev.kind == "fix_failed" {
                return ("xmark.circle.fill", .red)
            }
            if isStart {
                return ("play.circle", .white.opacity(0.42))
            }
            if ev.summary.contains("CHANGES_REQUESTED") {
                return ("exclamationmark.triangle.fill", .orange)
            }
            if ev.summary.contains("NEEDS_DECISION") {
                return ("questionmark.circle.fill", .yellow)
            }
            if ev.kind == "done" || ev.kind == "fix_done" {
                return ("checkmark.circle.fill", .green)
            }
            return ("circle.fill", .white.opacity(0.45))
        }()
        return VStack(alignment: .leading, spacing: 5) {
            Button {
                if hasDetail { toggleExpand("ev-\(ev.id)") }
            } label: {
                HStack(spacing: 7) {
                    if isRunningNow {
                        ProgressView()
                            .controlSize(.mini)
                            .scaleEffect(0.65)
                            .frame(width: 14, height: 14)
                    } else {
                        Image(systemName: iconSpec.name)
                            .font(.system(size: 13))
                            .foregroundStyle(iconSpec.color)
                            .frame(width: 14, height: 14)
                    }
                    if isStart {
                        Text(isRunningNow ? "进行中" : "Started")
                            .font(.system(size: 11.5, weight: isRunningNow ? .semibold : .regular))
                            .foregroundStyle(isRunningNow ? Color.cyan : .white.opacity(0.45))
                    }
                    if let actor = ev.actor, !actor.isEmpty {
                        Text(actor)
                            .font(.system(size: 12.5, weight: .semibold))
                            .foregroundStyle(.white.opacity(0.92))
                    }
                    Text(ev.summary)
                        .font(.system(size: 12.5))
                        .foregroundStyle(.white.opacity(0.72))
                        .lineLimit(1)
                    if hasDetail {
                        Image(systemName: isExp ? "chevron.down" : "chevron.right")
                            .font(.system(size: 9.5, weight: .medium))
                            .foregroundStyle(.white.opacity(0.38))
                    }
                    Spacer()
                }
                .padding(.vertical, 2)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if isExp, let detail = ev.detail, !detail.isEmpty {
                VStack(alignment: .leading, spacing: 8) {
                    Text(detail)
                        .font(.system(size: 11.5))
                        .foregroundStyle(.white.opacity(0.78))
                        .textSelection(.enabled)
                        .lineSpacing(3)
                    if let uStr = ev.url, let u = URL(string: uStr) {
                        Button("打开 GitHub PR") { NSWorkspace.shared.open(u) }
                            .buttonStyle(.bordered)
                            .controlSize(.mini)
                    }
                }
                .padding(11)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(cardColor, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 9, style: .continuous).strokeBorder(Color.white.opacity(0.08), lineWidth: 0.7))
                .padding(.leading, 18)
            }
        }
    }

    private func historyStreamRow(_ item: HistoryItem) -> some View {
        let isExp = expandedIDs.contains("his-\(item.id)")
        let badge = historyVerdictLabel(item)
        return VStack(alignment: .leading, spacing: 6) {
            Button {
                toggleExpand("his-\(item.id)")
            } label: {
                HStack(spacing: 7) {
                    Circle()
                        .fill(badge.color)
                        .frame(width: 6.5, height: 6.5)
                    Text("PR 评审")
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(.white.opacity(0.9))
                    Text("\(item.displayRepo)#\(item.number) \(badge.text)")
                        .font(.system(size: 12.5))
                        .foregroundStyle(.white.opacity(0.7))
                        .lineLimit(1)
                    if let u = item.usage, u.netTokens > 0 {
                        Text("· \(formatTokens(u.netTokens))")
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(.white.opacity(0.38))
                    }
                    Image(systemName: isExp ? "chevron.down" : "chevron.right")
                        .font(.system(size: 10, weight: .medium))
                        .foregroundStyle(.white.opacity(0.38))
                    Spacer()
                    Text("\(item.duration_sec)s")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(.white.opacity(0.35))
                }
                .padding(.vertical, 3)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if isExp {
                VStack(alignment: .leading, spacing: 10) {
                    Text(item.title)
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(.white.opacity(0.92))

                    Text(item.body.isEmpty ? item.summary : item.body)
                        .font(.system(size: 12))
                        .foregroundStyle(.white.opacity(0.78))
                        .textSelection(.enabled)
                        .lineSpacing(3)

                    if let tests = item.test_checklist, !tests.isEmpty {
                        VStack(alignment: .leading, spacing: 4) {
                            Text("🧪 待测试功能清单")
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(.orange)
                            ForEach(tests, id: \.self) { t in
                                Text("• \(t)")
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(.white.opacity(0.8))
                            }
                        }
                        .padding(10)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(Color.orange.opacity(0.08), in: RoundedRectangle(cornerRadius: 8))
                    }

                    HStack(spacing: 8) {
                        if let u = URL(string: item.url) {
                            Button("打开 PR") { NSWorkspace.shared.open(u) }
                                .buttonStyle(.bordered)
                                .controlSize(.small)
                        }
                        Button("重新 Review") {
                            store.triggerManualReview(repo: item.repo, number: item.number, note: "", agentSession: "")
                        }
                        .buttonStyle(.bordered)
                        .controlSize(.small)

                        if item.merged != true {
                            Button("立即派修") {
                                store.sendToAgentFix(repo: item.repo, number: item.number, reviewBody: item.body, agent: "", sessionID: "", note: "")
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.small)

                            Button("合并 PR") {
                                store.mergePR(repo: item.repo, number: item.number)
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.small)
                        }
                        Spacer()
                    }
                }
                .padding(14)
                .background(cardColor, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.white.opacity(0.08), lineWidth: 0.7))
                .padding(.leading, 16)
            }
        }
    }

    private func taskPill(_ text: String, dotColor: Color) -> some View {
        HStack(spacing: 5) {
            Circle().fill(dotColor).frame(width: 6, height: 6)
            Text(text)
                .font(.system(size: 11.5, weight: .medium))
                .foregroundStyle(.white.opacity(0.88))
                .lineLimit(1)
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 3)
        .background(Color.white.opacity(0.07), in: RoundedRectangle(cornerRadius: 6, style: .continuous))
    }

    private func historyVerdictLabel(_ item: HistoryItem) -> (text: String, color: Color) {
        if !item.ok { return ("执行失败", .red) }
        if item.merged == true { return ("评审通过，已自动合并", .purple) }
        if item.fix_dispatched == true { return ("建议修改，已派回修复", .blue) }
        let v = item.verdict ?? ""
        if v.contains("通过") { return ("评审通过", .green) }
        if v.contains("阻塞") || v.contains("风险") { return ("建议暂缓合并", .red) }
        return ("评审完成，建议修改", .orange)
    }

    private func toggleExpand(_ id: String) {
        if expandedIDs.contains(id) {
            expandedIDs.remove(id)
        } else {
            expandedIDs.insert(id)
        }
    }

    // MARK: - Bottom Chat / Command Bar

    private var bottomComposer: some View {
        VStack(spacing: 8) {
            // Orca-style live floating status pill when any Review / Fix / Deploy task is running
            if let active = store.activeTasks.first {
                let isReleaseDeploy = active.id.hasPrefix("release-deploy|")
                let isBetaDeploy = active.id.hasPrefix("beta-deploy|")
                let isDeploy = isBetaDeploy || isReleaseDeploy
                let isFix = !isDeploy && (active.id.hasPrefix("fix|") || active.stage.contains("修复"))
                let pillText = isReleaseDeploy
                    ? "正在发布生产 · \(active.title) · \(active.stage)"
                    : (isBetaDeploy
                        ? "正在部署 Beta · \(active.title) · \(active.stage)"
                        : "\(isFix ? "续接 Agent 修复" : "正在评审") \(active.displayRepo)#\(active.number) · \(active.stage)")
                let pillAccent: Color = isReleaseDeploy ? .orange : (isBetaDeploy ? .cyan : .white)
                HStack(spacing: 6) {
                    ProgressView()
                        .controlSize(.mini)
                        .scaleEffect(0.6)
                        .frame(width: 11, height: 11)
                    Text(pillText)
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(.white.opacity(0.86))
                        .lineLimit(1)
                    Text(formatDuration(active.elapsed_sec))
                        .font(.system(size: 10.5, design: .monospaced))
                        .foregroundStyle(isDeploy ? pillAccent : .white.opacity(0.55))
                    if store.activeTasks.count > 1 {
                        Text("+\(store.activeTasks.count - 1)")
                            .font(.system(size: 10.5, weight: .semibold, design: .monospaced))
                            .foregroundStyle(.yellow)
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 5)
                .background((isDeploy ? pillAccent.opacity(0.14) : Color.white.opacity(0.07)), in: Capsule())
                .overlay(Capsule().strokeBorder(isDeploy ? pillAccent.opacity(0.42) : Color.white.opacity(0.11), lineWidth: 0.7))
            }

            // Quick prompt chips + Beta sync countdown + today token usage
            HStack(spacing: 8) {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 7) {
                        quickChip("open 都看下吧")
                        quickChip("🚀 部署 Beta")
                        Button {
                            showReleaseDeploySheet = true
                        } label: {
                            Text("🚀 发布生产")
                                .font(.system(size: 11, weight: .medium))
                                .lineLimit(1)
                                .fixedSize(horizontal: true, vertical: false)
                                .foregroundStyle(.orange.opacity(0.92))
                                .padding(.horizontal, 9)
                                .padding(.vertical, 4)
                                .background(Color.orange.opacity(0.12), in: Capsule())
                                .overlay(Capsule().strokeBorder(Color.orange.opacity(0.35), lineWidth: 0.7))
                        }
                        .buttonStyle(.plain)
                        quickChip("📦 打包收银机")
                        if store.codeupSyncPendingSec > 0 {
                            Button {
                                selectedSegment = .running
                                store.sendChat("同步 Beta")
                            } label: {
                                HStack(spacing: 4) {
                                    Circle().fill(Color.cyan).frame(width: 5.5, height: 5.5)
                                    Text("Beta \(formatDuration(store.codeupSyncPendingSec)) · 立即推")
                                        .font(.system(size: 10.5, weight: .medium, design: .monospaced))
                                        .lineLimit(1)
                                }
                                .fixedSize(horizontal: true, vertical: false)
                                .foregroundStyle(.cyan)
                                .padding(.horizontal, 8)
                                .padding(.vertical, 4)
                                .background(Color.cyan.opacity(0.14), in: Capsule())
                                .overlay(Capsule().strokeBorder(Color.cyan.opacity(0.35), lineWidth: 0.7))
                            }
                            .buttonStyle(.plain)
                        } else if let firstDec = store.pendingDecisions.first, firstDec.reason != "db_migration" {
                            Button {
                                NSPasteboard.general.clearContents()
                                NSPasteboard.general.setString(firstDec.fixPrompt(), forType: .string)
                                store.showToast("📋 已复制 #\(firstDec.number) 修复指令，可直接粘贴给原会话")
                            } label: {
                                Text("📋 复制 #\(firstDec.number) 修复指令")
                                    .font(.system(size: 11))
                                    .lineLimit(1)
                                    .fixedSize(horizontal: true, vertical: false)
                                    .foregroundStyle(.white.opacity(0.68))
                                    .padding(.horizontal, 9)
                                    .padding(.vertical, 4)
                                    .background(Color.white.opacity(0.06), in: Capsule())
                            }
                            .buttonStyle(.plain)
                        }
                    }
                    .padding(.vertical, 1)
                }
                if let today = store.todayUsage, today.netTokens > 0 {
                    Text("今日 \(formatTokens(today.netTokens))")
                        .font(.system(size: 10.5, design: .monospaced))
                        .lineLimit(1)
                        .fixedSize(horizontal: true, vertical: false)
                        .foregroundStyle(.white.opacity(0.42))
                }
            }
            .frame(maxWidth: 880)

            HStack(spacing: 10) {
                TextField(
                    store.pendingDecisions.isEmpty
                        ? "输入指令，例如：open 都看下吧 / 审 #63 / 修 #42..."
                        : "直接回复待拍板问题，或输入指令（如 open 都看下吧）...",
                    text: $inputText
                )
                .textFieldStyle(.plain)
                .font(.system(size: 13))
                .foregroundStyle(.white)
                .onSubmit { submitInput() }

                Button {
                    submitInput()
                } label: {
                    Image(systemName: "arrow.up.circle.fill")
                        .font(.system(size: 22))
                        .foregroundStyle(inputText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? .white.opacity(0.22) : .white.opacity(0.9))
                }
                .buttonStyle(.plain)
                .disabled(inputText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
            .background(cardColor, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(Color.white.opacity(0.11), lineWidth: 0.8))
            .frame(maxWidth: 880)
        }
        .padding(.horizontal, isPopover ? 14 : 28)
        .padding(.vertical, 10)
        .background(bgColor)
    }

    private func quickChip(_ text: String) -> some View {
        Button {
            selectedSegment = .running
            store.sendChat(text)
        } label: {
            Text(text)
                .font(.system(size: 11))
                .lineLimit(1)
                .fixedSize(horizontal: true, vertical: false)
                .foregroundStyle(.white.opacity(0.68))
                .padding(.horizontal, 9)
                .padding(.vertical, 4)
                .background(Color.white.opacity(0.05), in: Capsule())
                .overlay(Capsule().strokeBorder(Color.white.opacity(0.09), lineWidth: 0.6))
        }
        .buttonStyle(.plain)
    }

    private func submitInput() {
        let trimmed = inputText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        inputText = ""
        selectedSegment = .running
        store.sendChat(trimmed)
    }

    // MARK: - Disconnected State

    private var disconnectedView: some View {
        VStack(spacing: 12) {
            Image(systemName: "bolt.slash")
                .font(.system(size: 32))
                .foregroundStyle(.white.opacity(0.4))
            Text("正在连接本地后台服务...")
                .font(.system(size: 14))
                .foregroundStyle(.white.opacity(0.65))
            if let err = store.lastError {
                Text(err)
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(.red.opacity(0.85))
            }
            HStack(spacing: 10) {
                Button(store.startingDaemon ? "正在启动..." : "启动后台服务") {
                    store.ensureDaemonRunning(force: true)
                }
                .buttonStyle(.borderedProminent)
                .disabled(store.startingDaemon)

                Button("重试") { store.refreshNow() }
                    .buttonStyle(.bordered)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

}
