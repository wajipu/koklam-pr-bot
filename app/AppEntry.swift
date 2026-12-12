import SwiftUI
import AppKit

@main
struct KoKLamPRBotApp: App {
    @StateObject private var store = BotStore()
    @Environment(\.openWindow) private var openWindow

    var body: some Scene {
        MenuBarExtra {
            MainStreamWindowView(store: store, isPopover: true) {
                openWindow(id: "main")
                NSApp.activate(ignoringOtherApps: true)
            }
        } label: {
            HStack(spacing: 4) {
                Image(systemName: store.menuBarSymbol)
                if !store.menuBarText.isEmpty {
                    Text(store.menuBarText)
                        .font(.system(size: 12, weight: .semibold, design: .monospaced))
                }
            }
        }
        .menuBarExtraStyle(.window)

        Window("KoKLam PR Bot", id: "main") {
            MainStreamWindowView(store: store, isPopover: false)
        }
        .defaultSize(width: 860, height: 680)
    }
}
