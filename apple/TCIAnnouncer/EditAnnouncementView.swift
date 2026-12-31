import AnnouncerCore
import SwiftUI

/// The sheet that adds an announcement or edits one.
struct EditAnnouncementView: View {
    @ObservedObject private var model: AnnouncerModel
    /// nil for a new one.
    private let entry: Announcement?
    /// The server the sheet was prefilled from.
    @State private var found: FoundServer?
    @State private var draft: Draft
    /// Why it was not saved, or cannot be tested.
    @State private var error: ValidationError?
    @State private var test = TestState.idle
    @State private var isAskingToDelete = false
    @FocusState private var focus: ValidationError.Field?
    @Environment(\.dismiss) private var dismiss

    private enum TestState: Equatable {
        case idle
        case running
        case passed(String)
        case failed(String)
    }

    init(model: AnnouncerModel, entry: Announcement?) {
        self.model = model
        self.entry = entry
        if let entry {
            _draft = State(initialValue: Draft(name: entry.name, host: entry.host, port: String(entry.port)))
        } else {
            let prefill = model.prefill
            _draft = State(initialValue: prefill?.draft ?? Draft(name: "", host: "", port: "40001"))
            _found = State(initialValue: prefill?.found)
        }
    }

    var body: some View {
        NavigationStack {
            Form {
                if let found {
                    Section { FoundServerNote(found: found) }
                }
                Section {
                    LabeledField("Name", text: $draft.name)
                        .focused($focus, equals: .name)
                    errorText(for: .name)
                }
                Section {
                    hostField
                    errorText(for: .host)
                    portField
                    errorText(for: .port)
                } footer: {
                    Text("Leave empty or type localhost for a TCI server on this device.")
                        .font(.footnote)
                        .foregroundStyle(.secondary)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                Section {
                    Button("Test", action: runTest)
                        .disabled(test == .running)
                    testResult
                    errorText(for: .none)
                }
                if entry != nil {
                    Section {
                        Button("Delete", role: .destructive) { isAskingToDelete = true }
                    }
                }
            }
            .formStyle(.grouped)
            .navigationTitle(entry == nil ? "Add a TCI server" : "Edit a TCI server")
            #if os(iOS)
            .navigationBarTitleDisplayMode(.inline)
            #endif
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button(entry == nil ? "Announce" : "Save", action: save)
                }
            }
        }
        #if os(macOS)
        .frame(width: 440, height: found == nil && entry == nil ? 370 : 450)
        #endif
        .alert(deleteQuestion(entry?.name ?? ""), isPresented: $isAskingToDelete) {
            Button("Delete", role: .destructive) {
                if let entry { model.delete(id: entry.id) }
                dismiss()
            }
            Button("Cancel", role: .cancel) {}
        }
        .onChange(of: draft.name) { _ in clearError(of: .name) }
        .onChange(of: draft.host) { _ in
            clearError(of: .host)
            test = .idle
        }
        .onChange(of: draft.port) { _ in
            clearError(of: .port)
            test = .idle
        }
    }

    private var hostField: some View {
        LabeledField("Host", text: $draft.host, prompt: "localhost, 192.168.1.50 or radio.local")
            .focused($focus, equals: .host)
            #if os(iOS)
            .textInputAutocapitalization(.never)
            .keyboardType(.URL)
            #endif
    }

    private var portField: some View {
        LabeledField("Port", text: $draft.port)
            .focused($focus, equals: .port)
            #if os(iOS)
            .keyboardType(.numberPad)
            #endif
    }

    @ViewBuilder private func errorText(for field: ValidationError.Field) -> some View {
        if let error, error.field == field {
            ErrorText(error.message)
        }
    }

    @ViewBuilder private var testResult: some View {
        switch test {
        case .idle:
            EmptyView()
        case .running:
            Text("Testing…")
                .foregroundStyle(.secondary)
        case .passed(let message):
            Label(message, systemImage: "checkmark.circle.fill")
                .foregroundStyle(.green)
        case .failed(let message):
            ErrorText(message)
        }
    }

    private func clearError(of field: ValidationError.Field) {
        if error?.field == field || error?.field == ValidationError.Field.none {
            error = nil
        }
    }

    private func save() {
        do {
            if let entry {
                try model.update(id: entry.id, draft)
            } else {
                try model.add(draft)
            }
            dismiss()
        } catch {
            self.error = error as? ValidationError
        }
    }

    private func runTest() {
        #if os(iOS)
        // The keyboard would cover the result.
        focus = nil
        #endif
        error = nil
        test = .running
        let asked = draft
        Task {
            let result = await model.test(asked)
            // An answer about an address that is no longer in the form says nothing.
            guard draft.host == asked.host, draft.port == asked.port else { return }
            switch result {
            case .success(let (info, suggestedName)):
                test = .passed(info.foundText)
                if draft.name.isEmpty { draft.name = suggestedName }
            case .failure(let failure) where failure.field == .none:
                test = .failed(failure.message + permissionHint(for: failure, host: asked.host))
            case .failure(let failure):
                test = .idle
                error = failure
            }
        }
    }

    /// iOS refuses connections to the local network while it asks the user to allow them.
    private func permissionHint(for failure: ValidationError, host: String) -> String {
        #if os(iOS)
        let isUnreachable = failure.message != TCIProbeError.notTCI.localizedDescription
        if isUnreachable, (try? classifyHost(host)) != .local {
            return " If iOS just asked for local network access, allow it and test again."
        }
        #endif
        return ""
    }
}

/// A text field that keeps its label when it has text. macOS forms do that by themselves.
private struct LabeledField: View {
    private let title: String
    @Binding private var text: String
    private let prompt: String

    init(_ title: String, text: Binding<String>, prompt: String = "") {
        self.title = title
        _text = text
        self.prompt = prompt
    }

    var body: some View {
        #if os(macOS)
        field
        #else
        VStack(alignment: .leading, spacing: 2) {
            Text(title)
                .font(.footnote)
                .foregroundStyle(.secondary)
                .accessibilityHidden(true)
            field
        }
        #endif
    }

    private var field: some View {
        TextField(title, text: $text, prompt: Text(prompt))
            .autocorrectionDisabled()
            .accessibilityLabel(title)
    }
}
