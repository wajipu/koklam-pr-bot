import SwiftUI
import AppKit
import UserNotifications

// MARK: - Native macOS Notification Center Delegate

final class NotificationDelegate: NSObject, UNUserNotificationCenterDelegate, @unchecked Sendable {
    static let shared = NotificationDelegate()

    func setup() {
        let center = UNUserNotificationCenter.current()
        center.delegate = self
        center.requestAuthorization(options: [.alert, .sound, .badge]) { _, _ in }
    }

    func send(title: String, subtitle: String, body: String, sound: String = "Glass") {
        let center = UNUserNotificationCenter.current()
        center.getNotificationSettings { [weak self] settings in
            let ok = settings.authorizationStatus == .authorized || settings.authorizationStatus == .provisional
            if ok {
                let content = UNMutableNotificationContent()
                content.title = title
                content.subtitle = subtitle
                content.body = body
                content.sound = UNNotificationSound(named: UNNotificationSoundName("\(sound).aiff"))
                let req = UNNotificationRequest(identifier: UUID().uuidString, content: content, trigger: nil)
                center.add(req) { err in
                    if err != nil {
                        self?.sendViaOsascript(title: title, subtitle: subtitle, body: body, sound: sound)
                    }
                }
            } else {
                if settings.authorizationStatus == .notDetermined {
                    center.requestAuthorization(options: [.alert, .sound, .badge]) { _, _ in }
                }
                self?.sendViaOsascript(title: title, subtitle: subtitle, body: body, sound: sound)
            }
        }
    }

    private func sendViaOsascript(title: String, subtitle: String, body: String, sound: String = "Glass") {
        func esc(_ s: String) -> String {
            s.replacingOccurrences(of: "\\", with: "\\\\")
             .replacingOccurrences(of: "\"", with: "\\\"")
             .replacingOccurrences(of: "\n", with: " ")
        }
        var script = "display notification \"\(esc(body))\" with title \"\(esc(title))\""
        if !subtitle.isEmpty {
            script += " subtitle \"\(esc(subtitle))\""
        }
        script += " sound name \"\(esc(sound))\""
        let p = Process()
        p.executableURL = URL(fileURLWithPath: "/usr/bin/osascript")
        p.arguments = ["-e", script]
        p.standardOutput = Pipe()
        p.standardError = Pipe()
        try? p.run()
    }

    func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        willPresent notification: UNNotification,
        withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void
    ) {
        completionHandler([.banner, .sound, .list])
    }
}

