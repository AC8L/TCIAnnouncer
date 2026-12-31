import AnnouncerCore
import SwiftUI

/// One announcement in the list: what it is, how it is doing, and its switch.
struct AnnouncementRow: View {
    let entry: Announcement
    let status: EntryStatus
    let setEnabled: (Bool) -> Void
    let edit: () -> Void

    var body: some View {
        HStack(spacing: 12) {
            #if os(macOS)
            description
            Button("Edit", action: edit)
                .accessibilityLabel("Edit \(entry.name)")
            #else
            Button(action: edit) {
                description
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityHint("Edits this announcement")
            #endif
            Toggle("Announce \(entry.name)", isOn: Binding(get: { entry.enabled }, set: setEnabled))
                .labelsHidden()
                .toggleStyle(.switch)
        }
    }

    private var description: some View {
        VStack(alignment: .leading, spacing: 3) {
            Text(entry.name)
                .font(.headline)
            Text(address)
                .font(.subheadline)
                .foregroundStyle(.secondary)
            HStack(alignment: .firstTextBaseline, spacing: 5) {
                Image(systemName: symbol.name)
                    .foregroundStyle(symbol.color)
                    .accessibilityHidden(true)
                Text(statusText)
                    .foregroundStyle(status.kind == .error ? Color.red : Color.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }
            .font(.footnote)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }

    /// An IPv6 address needs brackets to stand apart from the port.
    private var address: String {
        let bare = entry.host.contains(":") && !entry.host.hasPrefix("[")
        return "\(bare ? "[\(entry.host)]" : entry.host):\(entry.port)"
    }

    private var statusText: String {
        switch status.kind {
        case .disabled:
            return "Off"
        case .starting:
            return "Starting…"
        case .announcing:
            let isRenamed = status.announcedName != entry.name
            return "Announcing" + (isRenamed ? " as \"\(status.announcedName)\"" : "") + " → \(status.target)"
        case .error:
            return status.error
        }
    }

    private var symbol: (name: String, color: Color) {
        switch status.kind {
        case .disabled: return ("circle", .secondary)
        case .starting: return ("circle.dotted", .secondary)
        case .announcing: return ("circle.fill", .green)
        case .error: return ("exclamationmark.triangle.fill", .red)
        }
    }
}
