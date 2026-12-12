import SwiftUI
import AppKit
import UserNotifications

// MARK: - Settings Sheet (live edit config.json without touching code)

struct SettingsSheetView: View {
    @ObservedObject var store: BotStore
    let onClose: () -> Void

    @State private var cfg: BotConfigPayload?
    @State private var newRepo = ""
    @State private var newRepoPath = ""
    @State private var allowText = ""
    @State private var appIDText = ""
    @State private var appKeyPathText = ""
    @State private var reviewAgentText = "codex"
    @State private var reviewModelText = ""
    @State private var discoveredModels: [String: [String]] = [:]
    @State private var liveCommentOn = true
    @State private var betaDeployMode = "local_script"
    @State private var betaDeployScript = "~/.koklam-pr-bot/scripts/deploy-koklam-beta.sh"
    @State private var betaDebounceMin = 5
    @State private var dbMigrationMode = "auto_tiered"
    @State private var dbMigrationScript = "~/.koklam-pr-bot/scripts/run-beta-migration.sh"
    @State private var serversList: [ServerTargetConfig] = []
    @State private var sshHostCandidates: [SSHHostCandidate] = []
    @State private var editingServerID: String? = nil
    @State private var srvName = ""
    @State private var srvSSHHost = ""
    @State private var srvPrimaryContainer = ""
    @State private var srvContainersText = ""
    @State private var srvAllowRollback = false
    @State private var srvDiscovering = false
    @State private var srvDiscoverMsg = ""
    @State private var saving = false

    private let efforts = ["low", "medium", "high", "max"]
    private let fixers = ["codex", "claude", "agy", "pi", "opencode"]

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Label("设置", systemImage: "gearshape.fill")
                    .font(.system(size: 14.5, weight: .bold))
                Spacer()
                if let p = cfg?.config_path {
                    Button("打开配置文件") {
                        NSWorkspace.shared.open(URL(fileURLWithPath: p))
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.mini)
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 12)

            Divider().opacity(0.25)

            if let c = Binding($cfg) {
                ScrollView {
                    VStack(alignment: .leading, spacing: 14) {
                        // Toggles
                        VStack(alignment: .leading, spacing: 8) {
                            Text("自动化开关")
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(.secondary)
                            Toggle("新 PR / 新提交自动审查", isOn: c.auto_review)
                            Toggle("PR 评论 @koklam-pr-bot / @codex review 触发", isOn: c.comment_trigger)
                            Toggle("审查不通过时自动派回原会话修复", isOn: c.auto_fix)
                            VStack(alignment: .leading, spacing: 2) {
                                Toggle("找不到原会话时自动新开会话修复", isOn: c.fallback_new_session)
                                Text("关闭时不会擅自新开会话，会发通知并在「待拍板」等你选择")
                                    .font(.system(size: 10.5))
                                    .foregroundStyle(.secondary)
                            }
                            Toggle("审查通过自动合并 PR", isOn: c.auto_merge)
                            Toggle("开审先发 Working 占位评论并原地更新", isOn: $liveCommentOn)
                            Toggle("跳过草稿 PR (Draft)", isOn: c.skip_draft)
                        }
                        .toggleStyle(.switch)
                        .controlSize(.small)
                        .font(.system(size: 12.5))

                        Divider().opacity(0.25)

                        // Beta Auto-Deploy (Local Hub vs Codeup/Yunxiao)
                        VStack(alignment: .leading, spacing: 8) {
                            HStack {
                                Text("Beta 自动部署（koklam-plus）")
                                    .font(.system(size: 11.5, weight: .semibold))
                                    .foregroundStyle(.secondary)
                                Spacer()
                                Button("立即部署") {
                                    store.sendChat("部署 Beta")
                                    onClose()
                                }
                                .buttonStyle(.bordered)
                                .controlSize(.mini)
                                .disabled(betaDeployMode == "disabled")
                            }

                            HStack(spacing: 4) {
                                ForEach([("local_script", "本机脚本直发"), ("codeup", "推 Codeup 走云效"), ("disabled", "关闭")], id: \.0) { pair in
                                    let sel = betaDeployMode == pair.0
                                    Button(pair.1) {
                                        betaDeployMode = pair.0
                                    }
                                    .buttonStyle(.plain)
                                    .font(.system(size: 11, weight: sel ? .semibold : .regular))
                                    .frame(maxWidth: .infinity)
                                    .padding(.vertical, 5)
                                    .background(sel ? Color.accentColor : Color.primary.opacity(0.08), in: RoundedRectangle(cornerRadius: 6))
                                    .foregroundStyle(sel ? .white : .primary)
                                }
                            }

                            if betaDeployMode != "disabled" {
                                Stepper(value: $betaDebounceMin, in: 0...30) {
                                    HStack {
                                        Text("合并防抖等待").font(.system(size: 12))
                                        Spacer()
                                        Text(betaDebounceMin == 0 ? "立即（0 分钟）" : "\(betaDebounceMin) 分钟")
                                            .font(.system(size: 12, design: .monospaced))
                                            .foregroundStyle(.secondary)
                                    }
                                }
                            }

                            if betaDeployMode == "local_script" {
                                VStack(alignment: .leading, spacing: 4) {
                                    HStack {
                                        Text("自动部署脚本路径").font(.system(size: 11.5)).foregroundStyle(.secondary)
                                        Spacer()
                                        Button("打开脚本") {
                                            let expanded = (betaDeployScript as NSString).expandingTildeInPath
                                            NSWorkspace.shared.open(URL(fileURLWithPath: expanded))
                                        }
                                        .buttonStyle(.bordered)
                                        .controlSize(.mini)
                                    }
                                    TextField("~/.koklam-pr-bot/scripts/deploy-koklam-beta.sh", text: $betaDeployScript)
                                        .textFieldStyle(.roundedBorder)
                                        .font(.system(size: 11, design: .monospaced))
                                    Text("默认本机 Maven 并行打包 → rsync 上传 → Beta 服务器原地构镜像并重启容器（约 1.5 分钟，自动清工作区与缓存）")
                                        .font(.system(size: 10.5))
                                        .foregroundStyle(.secondary)
                                }
                            }
                        }

                        Divider().opacity(0.25)

                        // Beta DB Migration Plugin
                        VStack(alignment: .leading, spacing: 8) {
                            HStack {
                                Text("Beta DB 迁移执行插件（仅连接 koklam_beta）")
                                    .font(.system(size: 11.5, weight: .semibold))
                                    .foregroundStyle(.secondary)
                                Spacer()
                            }

                            HStack(spacing: 4) {
                                ForEach([("auto_tiered", "智能分级(低危自动)"), ("manual_approve", "全部一键审批"), ("disabled", "关闭(纯手动DBX)")], id: \.0) { pair in
                                    let sel = dbMigrationMode == pair.0
                                    Button(pair.1) {
                                        dbMigrationMode = pair.0
                                    }
                                    .buttonStyle(.plain)
                                    .font(.system(size: 11, weight: sel ? .semibold : .regular))
                                    .frame(maxWidth: .infinity)
                                    .padding(.vertical, 5)
                                    .background(sel ? Color.accentColor : Color.primary.opacity(0.08), in: RoundedRectangle(cornerRadius: 6))
                                    .foregroundStyle(sel ? .white : .primary)
                                }
                            }

                            if dbMigrationMode != "disabled" {
                                VStack(alignment: .leading, spacing: 4) {
                                    HStack {
                                        Text("迁移执行脚本路径").font(.system(size: 11.5)).foregroundStyle(.secondary)
                                        Spacer()
                                        Button("打开脚本") {
                                            let expanded = (dbMigrationScript as NSString).expandingTildeInPath
                                            NSWorkspace.shared.open(URL(fileURLWithPath: expanded))
                                        }
                                        .buttonStyle(.bordered)
                                        .controlSize(.mini)
                                    }
                                    TextField("~/.koklam-pr-bot/scripts/run-beta-migration.sh", text: $dbMigrationScript)
                                        .textFieldStyle(.roundedBorder)
                                        .font(.system(size: 11, design: .monospaced))
                                    Text("过审且本机编译通过后执行：低危增量 SQL 自动在 Beta 跑 2 遍验证幂等 + 只读审计；命中 DROP/DELETE/TRUNCATE/ALTER TYPE 时弹窗一键审批")
                                        .font(.system(size: 10.5))
                                        .foregroundStyle(.secondary)
                                }
                            }
                        }

                        Divider().opacity(0.25)

                        // Multi-Server Health Monitoring
                        VStack(alignment: .leading, spacing: 8) {
                            HStack {
                                Text("服务器状态监控 (\(serversList.count))")
                                    .font(.system(size: 11.5, weight: .semibold))
                                    .foregroundStyle(.secondary)
                                Spacer()
                                if editingServerID != nil {
                                    Button("取消编辑") {
                                        editingServerID = nil
                                        srvName = ""
                                        srvSSHHost = ""
                                        srvPrimaryContainer = ""
                                        srvContainersText = ""
                                        srvAllowRollback = false
                                        srvDiscoverMsg = ""
                                    }
                                    .buttonStyle(.bordered)
                                    .controlSize(.mini)
                                }
                            }

                            ForEach(serversList) { srv in
                                HStack(spacing: 8) {
                                    VStack(alignment: .leading, spacing: 2) {
                                        HStack(spacing: 6) {
                                            Text(srv.name)
                                                .font(.system(size: 12, weight: .semibold))
                                            Text(srv.ssh_host)
                                                .font(.system(size: 11, design: .monospaced))
                                                .foregroundStyle(.secondary)
                                            if srv.allow_rollback == true {
                                                Text("可回滚")
                                                    .font(.system(size: 9.5, weight: .medium))
                                                    .padding(.horizontal, 5)
                                                    .padding(.vertical, 1)
                                                    .background(Color.orange.opacity(0.18), in: Capsule())
                                                    .foregroundStyle(.orange)
                                            }
                                        }
                                        Text(srv.containers.isEmpty ? "自动监控全部运行中容器" : "监控 \(srv.containers.count) 个容器：" + srv.containers.map { $0.label }.joined(separator: "、"))
                                            .font(.system(size: 10.5))
                                            .foregroundStyle(.secondary)
                                            .lineLimit(1)
                                    }
                                    Spacer()
                                    Button("编辑") {
                                        editingServerID = srv.id
                                        srvName = srv.name
                                        srvSSHHost = srv.ssh_host
                                        srvPrimaryContainer = srv.primary_container ?? ""
                                        srvContainersText = srv.containers.map { "\($0.name)=\($0.label)" }.joined(separator: "\n")
                                        srvAllowRollback = srv.allow_rollback ?? false
                                        srvDiscoverMsg = ""
                                    }
                                    .buttonStyle(.bordered)
                                    .controlSize(.mini)
                                    Button {
                                        serversList.removeAll { $0.id == srv.id }
                                        if editingServerID == srv.id { editingServerID = nil }
                                    } label: {
                                        Image(systemName: "trash")
                                            .font(.system(size: 11))
                                            .foregroundStyle(.red.opacity(0.8))
                                    }
                                    .buttonStyle(.plain)
                                }
                                .padding(.horizontal, 8)
                                .padding(.vertical, 6)
                                .background(Color.primary.opacity(0.05), in: RoundedRectangle(cornerRadius: 7))
                            }

                            VStack(alignment: .leading, spacing: 6) {
                                Text(editingServerID == nil ? "添加新服务器（从本机 ~/.ssh/config 一键选择并设置标签）" : "编辑服务器：\(srvName)")
                                    .font(.system(size: 11, weight: .medium))
                                    .foregroundStyle(.secondary)

                                if !sshHostCandidates.isEmpty {
                                    ScrollView(.horizontal, showsIndicators: false) {
                                        HStack(spacing: 6) {
                                            ForEach(sshHostCandidates) { cand in
                                                let isPicked = srvSSHHost == cand.alias
                                                let alreadyAdded = serversList.contains(where: { $0.ssh_host == cand.alias })
                                                Button {
                                                    srvSSHHost = cand.alias
                                                    if srvName.trimmingCharacters(in: .whitespaces).isEmpty || editingServerID == nil {
                                                        let low = cand.alias.lowercased()
                                                        if low.contains("release") {
                                                            srvName = "Release"
                                                        } else if low == "koklam" {
                                                            srvName = "Beta"
                                                        } else {
                                                            srvName = cand.alias
                                                        }
                                                    }
                                                    srvDiscovering = true
                                                    srvDiscoverMsg = ""
                                                    Task {
                                                        let (ok, found, msg) = await store.discoverServerContainers(sshHost: cand.alias)
                                                        srvDiscovering = false
                                                        srvDiscoverMsg = msg
                                                        if ok && !found.isEmpty {
                                                            srvContainersText = found.map { "\($0.name)=\($0.label)" }.joined(separator: "\n")
                                                            srvPrimaryContainer = found.first?.name ?? ""
                                                        }
                                                    }
                                                } label: {
                                                    HStack(spacing: 4) {
                                                        Image(systemName: alreadyAdded ? "checkmark.circle.fill" : "terminal")
                                                            .font(.system(size: 10))
                                                            .foregroundStyle(alreadyAdded ? .green : (isPicked ? .white : .cyan))
                                                        Text(cand.alias)
                                                            .font(.system(size: 11, weight: .medium, design: .monospaced))
                                                        if let hn = cand.host_name, !hn.isEmpty, hn != cand.alias {
                                                            Text(hn)
                                                                .font(.system(size: 10, design: .monospaced))
                                                                .foregroundStyle(isPicked ? .white.opacity(0.8) : .secondary)
                                                        }
                                                    }
                                                    .padding(.horizontal, 8)
                                                    .padding(.vertical, 4)
                                                    .background(isPicked ? Color.accentColor : Color.primary.opacity(0.08), in: Capsule())
                                                    .foregroundStyle(isPicked ? .white : .primary)
                                                }
                                                .buttonStyle(.plain)
                                            }
                                        }
                                    }
                                }

                                HStack(spacing: 6) {
                                    TextField("标签名称（如 Release）", text: $srvName)
                                        .textFieldStyle(.roundedBorder)
                                        .font(.system(size: 11.5))
                                        .frame(width: 145)
                                    TextField("SSH Host（可点上方选择或手填）", text: $srvSSHHost)
                                        .textFieldStyle(.roundedBorder)
                                        .font(.system(size: 11.5, design: .monospaced))
                                    Button(srvDiscovering ? "探测中..." : "🔍 探测容器") {
                                        let host = srvSSHHost.trimmingCharacters(in: .whitespacesAndNewlines)
                                        guard !host.isEmpty else { return }
                                        srvDiscovering = true
                                        srvDiscoverMsg = ""
                                        Task {
                                            let (ok, found, msg) = await store.discoverServerContainers(sshHost: host)
                                            srvDiscovering = false
                                            srvDiscoverMsg = msg
                                            if ok && !found.isEmpty {
                                                srvContainersText = found.map { "\($0.name)=\($0.label)" }.joined(separator: "\n")
                                                if srvPrimaryContainer.isEmpty, let first = found.first {
                                                    srvPrimaryContainer = first.name
                                                }
                                            }
                                        }
                                    }
                                    .buttonStyle(.bordered)
                                    .controlSize(.small)
                                    .disabled(srvDiscovering || srvSSHHost.trimmingCharacters(in: .whitespaces).isEmpty)
                                }

                                if !srvDiscoverMsg.isEmpty {
                                    Text(srvDiscoverMsg)
                                        .font(.system(size: 10.5))
                                        .foregroundStyle(.secondary)
                                }

                                VStack(alignment: .leading, spacing: 3) {
                                    Text("监控容器（每行一个：容器名=显示名；留空则自动监控全部运行中容器）")
                                        .font(.system(size: 10.5))
                                        .foregroundStyle(.secondary)
                                    TextEditor(text: $srvContainersText)
                                        .font(.system(size: 11, design: .monospaced))
                                        .frame(height: 66)
                                        .padding(4)
                                        .background(Color.primary.opacity(0.05), in: RoundedRectangle(cornerRadius: 6))
                                        .overlay(RoundedRectangle(cornerRadius: 6).strokeBorder(Color.primary.opacity(0.14), lineWidth: 0.7))
                                }

                                HStack(spacing: 8) {
                                    TextField("主容器名（可选，用于展示版本与默认日志）", text: $srvPrimaryContainer)
                                        .textFieldStyle(.roundedBorder)
                                        .font(.system(size: 11, design: .monospaced))
                                    Toggle("允许回滚", isOn: $srvAllowRollback)
                                        .toggleStyle(.checkbox)
                                        .font(.system(size: 11))
                                    Button(editingServerID == nil ? "添加服务器" : "更新服务器") {
                                        let name = srvName.trimmingCharacters(in: .whitespacesAndNewlines)
                                        let host = srvSSHHost.trimmingCharacters(in: .whitespacesAndNewlines)
                                        guard !name.isEmpty, !host.isEmpty else { return }
                                        let parsedContainers: [ServerContainerConfig] = srvContainersText
                                            .split(separator: "\n")
                                            .compactMap { rawLine in
                                                let line = rawLine.trimmingCharacters(in: .whitespacesAndNewlines)
                                                if line.isEmpty { return nil }
                                                let parts = line.split(separator: "=", maxSplits: 1).map { $0.trimmingCharacters(in: .whitespaces) }
                                                let cname = parts[0]
                                                let clabel = parts.count > 1 && !parts[1].isEmpty ? parts[1] : cname
                                                return ServerContainerConfig(name: cname, label: clabel)
                                            }
                                        let primary = srvPrimaryContainer.trimmingCharacters(in: .whitespacesAndNewlines)
                                        let existing = editingServerID.flatMap { eid in serversList.first(where: { $0.id == eid }) }
                                        let newID = editingServerID ?? name.lowercased().replacingOccurrences(of: " ", with: "-")
                                        let item = ServerTargetConfig(
                                            id: newID,
                                            name: name,
                                            ssh_host: host,
                                            primary_container: primary.isEmpty ? parsedContainers.first?.name : primary,
                                            rollback_image_repo: existing?.rollback_image_repo,
                                            rollback_tag_prefix: existing?.rollback_tag_prefix,
                                            allow_rollback: srvAllowRollback,
                                            containers: parsedContainers
                                        )
                                        if let eid = editingServerID, let idx = serversList.firstIndex(where: { $0.id == eid }) {
                                            serversList[idx] = item
                                        } else {
                                            serversList.append(item)
                                        }
                                        editingServerID = nil
                                        srvName = ""
                                        srvSSHHost = ""
                                        srvPrimaryContainer = ""
                                        srvContainersText = ""
                                        srvAllowRollback = false
                                        srvDiscoverMsg = ""
                                    }
                                    .buttonStyle(.borderedProminent)
                                    .controlSize(.small)
                                    .disabled(srvName.trimmingCharacters(in: .whitespaces).isEmpty || srvSSHHost.trimmingCharacters(in: .whitespaces).isEmpty)
                                }
                            }
                            .padding(8)
                            .background(Color.primary.opacity(0.03), in: RoundedRectangle(cornerRadius: 8))
                        }

                        Divider().opacity(0.25)

                        // Parameters
                        VStack(alignment: .leading, spacing: 10) {
                            Text("执行参数")
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(.secondary)

                            HStack {
                                Text("Review 引擎").font(.system(size: 12))
                                Spacer()
                                HStack(spacing: 4) {
                                    ForEach(fixers, id: \.self) { ag in
                                        let sel = reviewAgentText == ag
                                        Button(ag) {
                                            if reviewAgentText != ag {
                                                reviewAgentText = ag
                                                let avail = discoveredModels[ag] ?? []
                                                if !reviewModelText.isEmpty && !avail.contains(reviewModelText) {
                                                    reviewModelText = ""
                                                }
                                            }
                                        }
                                        .buttonStyle(.plain)
                                        .font(.system(size: 11, weight: sel ? .semibold : .regular))
                                        .padding(.horizontal, 7)
                                        .padding(.vertical, 4)
                                        .background(sel ? Color.accentColor : Color.primary.opacity(0.08), in: RoundedRectangle(cornerRadius: 6))
                                        .foregroundStyle(sel ? .white : .primary)
                                    }
                                }
                            }

                            VStack(alignment: .leading, spacing: 6) {
                                let modelsForAgent = discoveredModels[reviewAgentText] ?? []
                                HStack {
                                    Text("Review 模型（已自动读取 \(reviewAgentText) 配置 · \(modelsForAgent.count) 个）")
                                        .font(.system(size: 11.5))
                                        .foregroundStyle(.secondary)
                                    Spacer()
                                }
                                Picker("", selection: Binding(
                                    get: {
                                        let cur = reviewModelText.trimmingCharacters(in: .whitespacesAndNewlines)
                                        if cur.isEmpty || modelsForAgent.contains(cur) { return cur }
                                        return "__custom__"
                                    },
                                    set: { val in
                                        if val != "__custom__" {
                                            reviewModelText = val
                                        }
                                    }
                                )) {
                                    Text("默认（跟随 \(reviewAgentText) CLI 配置）").tag("")
                                    ForEach(modelsForAgent, id: \.self) { m in
                                        Text(m).tag(m)
                                    }
                                    if !reviewModelText.isEmpty && !modelsForAgent.contains(reviewModelText) {
                                        Text("自定义: \(reviewModelText)").tag("__custom__")
                                    }
                                }
                                .labelsHidden()
                                .pickerStyle(.menu)
                                .frame(maxWidth: .infinity, alignment: .leading)

                                TextField("留空使用 CLI 默认模型，或手动输入模型名", text: $reviewModelText)
                                    .textFieldStyle(.roundedBorder)
                                    .font(.system(size: 11.5, design: .monospaced))
                            }

                            HStack {
                                Text("推理深度").font(.system(size: 12))
                                Spacer()
                                HStack(spacing: 4) {
                                    ForEach(efforts, id: \.self) { ef in
                                        let sel = (c.reasoning_effort.wrappedValue.isEmpty ? "high" : c.reasoning_effort.wrappedValue) == ef
                                        Button(ef) { c.reasoning_effort.wrappedValue = ef }
                                            .buttonStyle(.plain)
                                            .font(.system(size: 11, weight: sel ? .semibold : .regular))
                                            .padding(.horizontal, 8)
                                            .padding(.vertical, 4)
                                            .background(sel ? Color.accentColor : Color.primary.opacity(0.08), in: RoundedRectangle(cornerRadius: 6))
                                            .foregroundStyle(sel ? .white : .primary)
                                    }
                                }
                            }

                            HStack {
                                Text("新开会话修复 Agent").font(.system(size: 12))
                                Spacer()
                                HStack(spacing: 4) {
                                    ForEach(fixers, id: \.self) { ag in
                                        let sel = (c.fallback_fixer.wrappedValue.isEmpty ? "codex" : c.fallback_fixer.wrappedValue) == ag
                                        Button(ag) { c.fallback_fixer.wrappedValue = ag }
                                            .buttonStyle(.plain)
                                            .font(.system(size: 11, weight: sel ? .semibold : .regular))
                                            .padding(.horizontal, 7)
                                            .padding(.vertical, 4)
                                            .background(sel ? Color.accentColor : Color.primary.opacity(0.08), in: RoundedRectangle(cornerRadius: 6))
                                            .foregroundStyle(sel ? .white : .primary)
                                    }
                                }
                            }

                            HStack {
                                Text("最大自动修复轮数").font(.system(size: 12))
                                Spacer()
                                Stepper("\(c.max_fix_rounds.wrappedValue) 轮", value: c.max_fix_rounds, in: 1...10)
                                    .font(.system(size: 12, design: .monospaced))
                            }

                            HStack {
                                Text("轮询间隔").font(.system(size: 12))
                                Spacer()
                                Stepper("\(c.poll_interval_seconds.wrappedValue) 秒", value: c.poll_interval_seconds, in: 30...600, step: 30)
                                    .font(.system(size: 12, design: .monospaced))
                            }

                            HStack {
                                Text("并发上限（重启生效）").font(.system(size: 12))
                                Spacer()
                                Stepper("\(c.concurrency.wrappedValue) 个", value: c.concurrency, in: 1...8)
                                    .font(.system(size: 12, design: .monospaced))
                            }

                            VStack(alignment: .leading, spacing: 4) {
                                Text("评论触发白名单（GitHub 用户名，逗号分隔，留空不限）")
                                    .font(.system(size: 11))
                                    .foregroundStyle(.secondary)
                                TextField("例如：wajipu", text: $allowText)
                                    .textFieldStyle(.roundedBorder)
                                    .font(.system(size: 11.5, design: .monospaced))
                            }

                            VStack(alignment: .leading, spacing: 5) {
                                Text("GitHub App [Bot] 身份（可选，填了就显示专属 Bot 头像和标签）")
                                    .font(.system(size: 11))
                                    .foregroundStyle(.secondary)
                                HStack(spacing: 6) {
                                    TextField("App ID", text: $appIDText)
                                        .textFieldStyle(.roundedBorder)
                                        .font(.system(size: 11.5, design: .monospaced))
                                        .frame(width: 100)
                                    TextField("私钥路径（如 ~/.koklam-pr-bot/app.pem）", text: $appKeyPathText)
                                        .textFieldStyle(.roundedBorder)
                                        .font(.system(size: 11.5, design: .monospaced))
                                }
                            }
                        }

                        Divider().opacity(0.25)

                        // Repos
                        VStack(alignment: .leading, spacing: 8) {
                            Text("监听仓库 (\(c.repos.wrappedValue.count))")
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(.secondary)

                            ForEach(c.repos.wrappedValue, id: \.self) { r in
                                HStack {
                                    Text(r)
                                        .font(.system(size: 11.5, design: .monospaced))
                                        .lineLimit(1)
                                    Spacer()
                                    Button {
                                        c.repos.wrappedValue.removeAll { $0 == r }
                                    } label: {
                                        Image(systemName: "trash")
                                            .font(.system(size: 11))
                                            .foregroundStyle(.red.opacity(0.8))
                                    }
                                    .buttonStyle(.plain)
                                }
                                .padding(.horizontal, 8)
                                .padding(.vertical, 5)
                                .background(Color.primary.opacity(0.05), in: RoundedRectangle(cornerRadius: 6))
                            }

                            HStack(spacing: 6) {
                                TextField("owner/repo", text: $newRepo)
                                    .textFieldStyle(.roundedBorder)
                                    .font(.system(size: 11.5))
                                TextField("可选：本地路径", text: $newRepoPath)
                                    .textFieldStyle(.roundedBorder)
                                    .font(.system(size: 11.5))
                                Button("添加") {
                                    let r = newRepo.trimmingCharacters(in: .whitespaces)
                                    guard !r.isEmpty, r.contains("/") else { return }
                                    if !c.repos.wrappedValue.contains(r) {
                                        c.repos.wrappedValue.append(r)
                                    }
                                    let p = newRepoPath.trimmingCharacters(in: .whitespaces)
                                    if !p.isEmpty {
                                        var map = c.local_repo_map.wrappedValue ?? [:]
                                        map[r] = p
                                        c.local_repo_map.wrappedValue = map
                                    }
                                    newRepo = ""
                                    newRepoPath = ""
                                }
                                .buttonStyle(.bordered)
                                .controlSize(.small)
                            }
                        }
                    }
                    .padding(16)
                }
            } else {
                ProgressView("加载配置中...")
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            }

            Divider().opacity(0.25)

            HStack {
                Spacer()
                Button("取消", action: onClose)
                Button(saving ? "保存中..." : "保存设置") {
                    guard var current = cfg else { return }
                    let parsed = allowText
                        .split(separator: ",")
                        .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
                        .filter { !$0.isEmpty }
                    current.allowed_commenters = parsed
                    current.review_agent = reviewAgentText
                    current.review_model = reviewModelText.trimmingCharacters(in: .whitespacesAndNewlines)
                    current.discovered_models = nil
                    current.live_status_comment = liveCommentOn
                    current.github_app_id = appIDText.trimmingCharacters(in: .whitespacesAndNewlines)
                    current.github_app_private_key = appKeyPathText.trimmingCharacters(in: .whitespacesAndNewlines)
                    current.beta_deploy_mode = betaDeployMode
                    current.beta_deploy_script = betaDeployScript.trimmingCharacters(in: .whitespacesAndNewlines)
                    current.beta_debounce_minutes = betaDebounceMin
                    current.db_migration_mode = dbMigrationMode
                    current.db_migration_script = dbMigrationScript.trimmingCharacters(in: .whitespacesAndNewlines)
                    current.servers = serversList
                    current.ssh_hosts = nil
                    saving = true
                    Task {
                        _ = await store.saveConfig(current)
                        saving = false
                        onClose()
                    }
                }
                .buttonStyle(.borderedProminent)
                .disabled(cfg == nil || saving)
                .keyboardShortcut(.defaultAction)
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 10)
        }
        .frame(width: 400, height: 540)
        .task {
            let loaded = await store.fetchConfig()
            cfg = loaded
            allowText = (loaded?.allowed_commenters ?? []).joined(separator: ", ")
            reviewAgentText = (loaded?.review_agent?.isEmpty == false ? loaded?.review_agent : nil) ?? "codex"
            reviewModelText = loaded?.review_model ?? ""
            discoveredModels = loaded?.discovered_models ?? [:]
            liveCommentOn = loaded?.live_status_comment ?? true
            appIDText = loaded?.github_app_id ?? ""
            appKeyPathText = loaded?.github_app_private_key ?? ""
            betaDeployMode = (loaded?.beta_deploy_mode?.isEmpty == false ? loaded?.beta_deploy_mode : nil) ?? "local_script"
            betaDeployScript = (loaded?.beta_deploy_script?.isEmpty == false ? loaded?.beta_deploy_script : nil) ?? "~/.koklam-pr-bot/scripts/deploy-koklam-beta.sh"
            betaDebounceMin = loaded?.beta_debounce_minutes ?? 5
            dbMigrationMode = (loaded?.db_migration_mode?.isEmpty == false ? loaded?.db_migration_mode : nil) ?? "auto_tiered"
            dbMigrationScript = (loaded?.db_migration_script?.isEmpty == false ? loaded?.db_migration_script : nil) ?? "~/.koklam-pr-bot/scripts/run-beta-migration.sh"
            serversList = loaded?.servers ?? []
            sshHostCandidates = loaded?.ssh_hosts ?? []
        }
    }
}

