import SwiftUI

// MARK: - Visual Flow Topology Card (magpie-style Bezier diagram)

struct PipelineTopologyCard: View {
    let isReviewing: Bool
    let activeCount: Int
    let activeSources: Set<String>
    let hasMerged: Bool
    let hasFixed: Bool

    var body: some View {
        ZStack {
            // Smooth Bezier connectors
            Canvas { ctx, size in
                let midX = size.width * 0.48
                let midY = size.height * 0.5
                let leftX = size.width * 0.30
                let rightX = size.width * 0.66
                let ys: [CGFloat] = [size.height * 0.23, size.height * 0.50, size.height * 0.77]

                let leftActive = [
                    activeSources.contains("auto"),
                    activeSources.contains("comment"),
                    activeSources.contains("manual")
                ]
                let rightActive = [isReviewing, hasFixed, hasMerged]
                let rightColors: [Color] = [.orange, .blue, .purple]

                for (i, y) in ys.enumerated() {
                    var lp = Path()
                    lp.move(to: CGPoint(x: leftX, y: y))
                    lp.addCurve(
                        to: CGPoint(x: midX - 20, y: midY),
                        control1: CGPoint(x: (leftX + midX) * 0.5, y: y),
                        control2: CGPoint(x: (leftX + midX) * 0.5, y: midY)
                    )
                    ctx.stroke(lp, with: .color(leftActive[i] ? .cyan.opacity(0.85) : .white.opacity(0.14)), lineWidth: leftActive[i] ? 1.8 : 1.1)

                    var rp = Path()
                    rp.move(to: CGPoint(x: midX + 20, y: midY))
                    rp.addCurve(
                        to: CGPoint(x: rightX, y: y),
                        control1: CGPoint(x: (midX + rightX) * 0.5, y: midY),
                        control2: CGPoint(x: (midX + rightX) * 0.5, y: y)
                    )
                    ctx.stroke(rp, with: .color(rightActive[i] ? rightColors[i].opacity(0.8) : .white.opacity(0.14)), lineWidth: rightActive[i] ? 1.8 : 1.1)
                }
            }

            HStack(spacing: 0) {
                // Left: Sources
                VStack(alignment: .trailing, spacing: 8) {
                    nodePill(icon: "arrow.triangle.pull", text: "GitHub PR", color: .cyan, lit: activeSources.contains("auto"))
                    nodePill(icon: "text.bubble", text: "@codex 评论", color: .cyan, lit: activeSources.contains("comment"))
                    nodePill(icon: "hand.tap", text: "手动触发", color: .cyan, lit: activeSources.contains("manual"))
                }
                .frame(width: 118, alignment: .trailing)

                Spacer()

                // Center Hub
                ZStack {
                    Circle()
                        .fill(Color.black.opacity(0.32))
                        .frame(width: 44, height: 44)
                        .overlay(
                            Circle().strokeBorder(
                                (isReviewing ? Color.orange : Color.white.opacity(0.22)),
                                lineWidth: isReviewing ? 1.8 : 1
                            )
                        )
                    VStack(spacing: 1) {
                        Image(systemName: isReviewing ? "bolt.fill" : "cpu")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(isReviewing ? .orange : .cyan)
                        if isReviewing {
                            Text("\(activeCount)")
                                .font(.system(size: 9, weight: .bold, design: .monospaced))
                                .foregroundStyle(.orange)
                        }
                    }
                }

                Spacer()

                // Right: Execution & Outcomes
                VStack(alignment: .leading, spacing: 8) {
                    nodePill(icon: "magnifyingglass", text: "Codex 审查", color: .orange, lit: isReviewing)
                    nodePill(icon: "wrench.and.screwdriver", text: "Agent 派修", color: .blue, lit: hasFixed)
                    nodePill(icon: "arrow.triangle.merge", text: "自动合并", color: .purple, lit: hasMerged)
                }
                .frame(width: 132, alignment: .leading)
            }
            .padding(.horizontal, 12)
        }
        .frame(height: 112)
        .background(Color.black.opacity(0.22), in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(Color.white.opacity(0.08), lineWidth: 0.7))
    }

    private func nodePill(icon: String, text: String, color: Color, lit: Bool) -> some View {
        HStack(spacing: 5) {
            Circle().fill(lit ? color : Color.secondary.opacity(0.45)).frame(width: 5.5, height: 5.5)
            Image(systemName: icon).font(.system(size: 9.5)).foregroundStyle(lit ? color : .secondary)
            Text(text).font(.system(size: 10.5, weight: lit ? .semibold : .regular))
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 4)
        .background(Color.primary.opacity(lit ? 0.11 : 0.05), in: RoundedRectangle(cornerRadius: 7, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 7, style: .continuous).strokeBorder(lit ? color.opacity(0.45) : Color.white.opacity(0.07), lineWidth: 0.7))
    }
}

