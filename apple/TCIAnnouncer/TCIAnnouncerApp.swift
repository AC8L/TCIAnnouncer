import AnnouncerCore
import SwiftUI

@main
struct TCIAnnouncerApp: App {
    @StateObject private var model: AnnouncerModel
    #if os(macOS)
    @StateObject private var launchAtLogin = LaunchAtLogin()
    #endif

    init() {
        let model = AnnouncerModel(store: AnnouncementStore(), publisher: DNSSDPublisher(),
                                   machineName: Self.machineName)
        // Here, not in a view: on macOS the app announces with no window open.
        model.start()
        _model = StateObject(wrappedValue: model)
    }

    var body: some Scene {
        #if os(macOS)
        // The value names the one window: opening it again brings it to the front.
        WindowGroup(id: MenuBarContent.windowID, for: String.self) { _ in
            ContentView(model: model)
        } defaultValue: {
            MenuBarContent.windowID
        }
        .defaultSize(width: 460, height: 340)
        .windowResizability(.contentSize)
        .commands {
            // One window is enough.
            CommandGroup(replacing: .newItem) {}
        }

        MenuBarExtra("TCI Announcer", systemImage: "antenna.radiowaves.left.and.right") {
            MenuBarContent(model: model, launchAtLogin: launchAtLogin)
        }
        #else
        WindowGroup {
            ContentView(model: model)
        }
        #endif
    }

    private static var machineName: String {
        let name = shortHostname(ProcessInfo.processInfo.hostName)
        #if os(iOS)
        if name.isEmpty || name == "localhost" {
            return UIDevice.current.name
        }
        #endif
        return name
    }
}

#if os(macOS)
/// The menu of the menu bar item.
private struct MenuBarContent: View {
    static let windowID = "main"

    @ObservedObject var model: AnnouncerModel
    @ObservedObject var launchAtLogin: LaunchAtLogin
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        Text(summary)
        Divider()
        Button("Open TCI Announcer", action: open)
        Toggle("Launch at Login", isOn: $launchAtLogin.isOn)
        Divider()
        Button("Quit") { NSApplication.shared.terminate(nil) }
    }

    private var summary: String {
        let count = model.announcements.filter { model.status(for: $0.id).kind == .announcing }.count
        switch count {
        case 0: return "Nothing announced"
        case 1: return "Announcing 1 TCI server"
        default: return "Announcing \(count) TCI servers"
        }
    }

    private func open() {
        NSApplication.shared.activate(ignoringOtherApps: true)
        openWindow(id: Self.windowID, value: Self.windowID)
    }
}
#endif
