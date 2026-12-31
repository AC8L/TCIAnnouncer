#if os(macOS)
import AppKit
import ServiceManagement

/// The "Launch at Login" switch. macOS keeps the setting.
@MainActor
final class LaunchAtLogin: ObservableObject {
    var isOn: Bool {
        get { SMAppService.mainApp.status == .enabled }
        set {
            objectWillChange.send()
            do {
                if newValue {
                    try SMAppService.mainApp.register()
                } else {
                    try SMAppService.mainApp.unregister()
                }
            } catch {
                show(error)
            }
        }
    }

    private func show(_ error: Error) {
        let alert = NSAlert()
        alert.alertStyle = .warning
        alert.messageText = "Launch at Login could not be changed."
        alert.informativeText = error.localizedDescription
        NSApplication.shared.activate(ignoringOtherApps: true)
        alert.runModal()
    }
}
#endif
