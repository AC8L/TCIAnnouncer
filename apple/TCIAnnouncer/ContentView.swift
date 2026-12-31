import AnnouncerCore
import SwiftUI

/// The main screen: the announcements and, while there are none, the TCI server found on this device.
struct ContentView: View {
    @ObservedObject var model: AnnouncerModel

    @State private var sheet: Sheet?
    @State private var entryToDelete: Announcement?
    @State private var isDetecting = false
    #if os(iOS)
    @AppStorage("keepAliveInBackground") private var keepsAlive = false
    @StateObject private var keepAlive = BackgroundKeepAlive()
    #endif

    private enum Sheet: Identifiable {
        case add
        case edit(Announcement)

        var id: String {
            switch self {
            case .add: return ""
            case .edit(let entry): return entry.id
            }
        }
    }

    var body: some View {
        NavigationStack {
            sections
                .navigationTitle("TCI Announcer")
                .toolbar {
                    ToolbarItem(placement: .primaryAction) {
                        Button { sheet = .add } label: {
                            Label("Add a TCI server", systemImage: "plus")
                        }
                        .help("Add a TCI server")
                    }
                }
        }
        #if os(macOS)
        .frame(width: 460)
        .frame(minHeight: 260)
        #endif
        .sheet(item: $sheet) { sheet in
            switch sheet {
            case .add: EditAnnouncementView(model: model, entry: nil)
            case .edit(let entry): EditAnnouncementView(model: model, entry: entry)
            }
        }
        .alert(deleteQuestion(entryToDelete?.name ?? ""), isPresented: isAskingToDelete, presenting: entryToDelete) { entry in
            Button("Delete", role: .destructive) { model.delete(id: entry.id) }
            Button("Cancel", role: .cancel) {}
        }
        .task { await detect() }
        .onReceive(NotificationCenter.default.publisher(for: Self.didBecomeActive)) { _ in
            becameActive()
        }
        #if os(iOS)
        .onAppear { keepAlive.setWanted(shouldKeepAlive) }
        .onChange(of: shouldKeepAlive) { keepAlive.setWanted($0) }
        #endif
    }

    // MARK: The list

    private var sections: some View {
        #if os(macOS)
        Form { announcementsSection }
            .formStyle(.grouped)
        #else
        List {
            announcementsSection
            backgroundSection
        }
        #endif
    }

    private var announcementsSection: some View {
        Section {
            ForEach(model.announcements) { entry in
                AnnouncementRow(entry: entry, status: model.status(for: entry.id),
                                setEnabled: { model.setEnabled(id: entry.id, $0) },
                                edit: { sheet = .edit(entry) })
                    .swipeActions(edge: .trailing) {
                        // Not the destructive role: it takes the row away before the question.
                        Button("Delete") { entryToDelete = entry }
                            .tint(.red)
                    }
                    .contextMenu {
                        Button("Delete", role: .destructive) { entryToDelete = entry }
                    }
            }
            if model.announcements.isEmpty {
                Text("Nothing is announced yet. Add a TCI server.")
                    .foregroundStyle(.secondary)
                if let found = model.prefill?.found {
                    FoundServerNote(found: found)
                    Button("Announce it") { sheet = .add }
                }
            }
        }
    }

    private var isAskingToDelete: Binding<Bool> {
        Binding(get: { entryToDelete != nil }, set: { if !$0 { entryToDelete = nil } })
    }

    // MARK: Becoming active

    #if os(macOS)
    private static let didBecomeActive = NSApplication.didBecomeActiveNotification
    #else
    private static let didBecomeActive = UIApplication.didBecomeActiveNotification
    #endif

    private func becameActive() {
        #if os(iOS)
        // iOS drops the Bonjour registrations of an app it has suspended.
        model.restartPublishing()
        keepAlive.setWanted(shouldKeepAlive)
        #endif
        Task { await detect() }
    }

    /// At launch the view appears and the app becomes active: one look is enough.
    private func detect() async {
        guard !isDetecting else { return }
        isDetecting = true
        await model.refreshDetection()
        isDetecting = false
    }

    // MARK: Staying awake in the background

    #if os(iOS)
    private var shouldKeepAlive: Bool {
        keepsAlive && model.announcements.contains(where: \.enabled)
    }

    private var backgroundSection: some View {
        Section {
            Toggle("Keep announcing in background", isOn: $keepsAlive)
            if let failure = keepAlive.failure {
                ErrorText(failure)
            }
        } header: {
            Text("Background")
        } footer: {
            Text("iOS stops announcing shortly after you leave the app. With this on, the app stays awake by playing silence, which uses some battery. It does not interrupt other audio.")
        }
    }
    #endif
}

/// Asked before an announcement is deleted, in the list and in the edit sheet.
func deleteQuestion(_ name: String) -> String {
    "Stop announcing \"\(name)\" and remove it?"
}

/// Tells of a TCI server running on this device.
struct FoundServerNote: View {
    let found: FoundServer

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Label("Found \(found.info.serverName) on this device (TCI on port \(String(found.port))).",
                  systemImage: "antenna.radiowaves.left.and.right")
            if found.loopbackOnly {
                Label("It only listens on this device's loopback address, so other programs cannot reach it through the announcement. Allow network connections in the TCI program.",
                      systemImage: "exclamationmark.triangle")
                    .font(.footnote)
                    .foregroundStyle(.orange)
            }
        }
        .fixedSize(horizontal: false, vertical: true)
    }
}

struct ErrorText: View {
    private let message: String

    init(_ message: String) {
        self.message = message
    }

    var body: some View {
        Text(message)
            .font(.footnote)
            .foregroundStyle(.red)
            .fixedSize(horizontal: false, vertical: true)
    }
}
