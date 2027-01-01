import GodwitKit
import SwiftUI

/// Wit is not set up: the one sentence that says how, and the button that does it.
struct WitSetup: View {
    @Environment(Router.self) private var router
    var body: some View {
        ContentUnavailableView {
            Label("Wit n'est pas encore réglé", systemImage: "sparkles")
        } description: {
            Text("Sur votre Mac, ouvrez Réglages › Appareils, puis scannez à nouveau son code avec cet \(PairingUI.device).")
        } actions: {
            Button("Scanner le code du Mac", systemImage: "qrcode.viewfinder") { router.sheet = .pairing(link: nil) }.buttonStyle(.borderedProminent)
        }
    }
}

/// The page « Wit »: the conversation in the place of a mail.
struct WitPage: View {
    @Environment(Router.self) private var router

    var body: some View {
        let wit = Wit.shared
        Group {
            if wit.isReady { WitConversation(session: wit.page).id(ObjectIdentifier(wit.page)) } else { WitSetup() }
        }
        .navigationTitle(Text(verbatim: wit.page.isNew ? "Wit" : wit.page.title))
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            if wit.isReady {
                ToolbarItem(placement: .topBarTrailing) { Button("Nouvelle conversation", systemImage: "square.and.pencil") { wit.newConversation(inPanel: false) }.disabled(wit.page.isNew) }
            }
        }
        .onDisappear { wit.leavePage() }
    }
}

/// The list beside it.
struct WitList: View {
    @Environment(Router.self) private var router
    @Environment(\.windowWidth) private var width

    var body: some View {
        let wit = Wit.shared
        WitConversations(chosen: width == .compact ? nil : wit.page.id) { wit.open($0, router) }
            .navigationTitle("Conversations")
            .toolbar {
                if wit.isReady {
                    ToolbarItem(placement: .topBarTrailing) {
                        Button("Nouvelle conversation", systemImage: "square.and.pencil") {
                            wit.newConversation(inPanel: false)
                            router.compactColumn = .detail
                        }
                    }
                }
            }
    }
}

/// The column beside the mail, and Wit's key, ⌥⌘N, as on the Mac.
struct WitColumn: ViewModifier {
    let isWide: Bool
    @Environment(Router.self) private var router

    func body(content: Content) -> some View {
        // The page has Wit already, and a narrow window has the sheet.
        let fits = isWide && router.mailbox != .wit
        content
            .inspector(isPresented: Binding { router.showsWit && fits } set: { if !$0, fits { router.showsWit = false } }) {
                WitPanel(isColumn: true).inspectorColumnWidth(min: 320, ideal: 380, max: 520)
            }
            .background {
                Button("Nouvelle conversation avec Wit") { if !router.isCovered { Wit.shared.startConversation(router) } }
                    .keyboardShortcut("n", modifiers: [.command, .option]).opacity(0).accessibilityHidden(true)
            }
    }
}

/// Over a mail; halfway down, the mail shows behind it.
struct WitSheet: View {
    @State private var detent = PresentationDetent.large
    var body: some View { WitPanel().presentationDetents([.medium, .large], selection: $detent).presentationDragIndicator(.visible) }
}

/// Wit over a mail on a narrow screen, and beside it on a wide one.
struct WitPanel: View {
    /// The column has no sheet to close.
    var isColumn = false
    @Environment(Router.self) private var router
    @Environment(\.dismiss) private var dismiss
    @State private var showsList = false

    var body: some View {
        let wit = Wit.shared
        NavigationStack {
            Group {
                if wit.isReady { WitConversation(session: wit.panel).id(ObjectIdentifier(wit.panel)) } else { WitSetup() }
            }
            .navigationTitle(Text(verbatim: wit.panel.isNew ? "Wit" : wit.panel.title))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Fermer", systemImage: "xmark", role: .close) { if isColumn { router.showsWit = false } else { dismiss() } }
                }
                if wit.isReady {
                    ToolbarItemGroup(placement: .topBarTrailing) {
                        Button("Conversations", systemImage: "clock.arrow.circlepath") { showsList = true }
                        Button("Nouvelle conversation", systemImage: "square.and.pencil") { wit.newConversation(inPanel: true) }.disabled(wit.panel.isNew)
                    }
                }
            }
            .navigationDestination(isPresented: $showsList) {
                WitConversations(chosen: nil) { wit.open(inPanel: $0); showsList = false }.navigationTitle("Conversations").navigationBarTitleDisplayMode(.inline)
            }
        }
    }
}

/// Every conversation, by day: search, open, delete.
struct WitConversations: View {
    let chosen: Int?
    let open: (Int) -> Void
    @State private var text = ""
    @State private var deleted: Core.Conversation?

    private var found: [Core.Conversation] {
        let all = Wit.shared.conversations ?? []
        return text.allSatisfy(\.isWhitespace) ? all : all.filter { $0.title.localizedStandardContains(text.trimmingCharacters(in: .whitespaces)) }
    }

    var body: some View {
        List {
            ForEach(days, id: \.title) { day in
                Section(day.title) {
                    ForEach(day.conversations, id: \.id) { c in
                        Button { open(c.id) } label: { row(c) }
                            .buttonStyle(.plain)
                            .listRowBackground(c.id == chosen ? Color(.secondarySystemFill) : nil)
                            .swipeActions { Button("Supprimer", systemImage: "trash", role: .destructive) { delete(c) } }
                            .contextMenu { Button("Supprimer", systemImage: "trash", role: .destructive) { delete(c) } }
                    }
                }
            }
        }
        .listStyle(.plain)
        .searchable(text: $text, prompt: "Rechercher")
        .overlay {
            if Wit.shared.conversations == nil { ProgressView() } else if found.isEmpty {
                if text.isEmpty { ContentUnavailableView("Aucune conversation", systemImage: "bubble.left.and.bubble.right", description: Text("Vos questions à Wit sont gardées ici, sur cet \(PairingUI.device).")) } else { ContentUnavailableView.search(text: text) }
            }
        }
        .task { await Wit.shared.loadConversations() }
        .confirmationDialog("Wit répond encore", isPresented: Binding { deleted != nil } set: { if !$0 { deleted = nil } }, titleVisibility: .visible, presenting: deleted) { c in
            Button("Arrêter et supprimer", role: .destructive) { Task { await Wit.shared.delete(c) } }
        }
    }

    private func delete(_ c: Core.Conversation) { if c.answering || c.awaiting { deleted = c } else { Task { await Wit.shared.delete(c) } } }

    private func row(_ c: Core.Conversation) -> some View {
        HStack(spacing: 10) {
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: c.title.isEmpty ? "Conversation" : c.title).lineLimit(2)
                if c.awaiting { Text("Attend votre accord").font(.footnote).foregroundStyle(.orange) }
            }
            Spacer(minLength: 8)
            if c.answering { ProgressView() } else { Text(verbatim: ReaderWords.short(c.updatedAt.date)).font(.footnote).foregroundStyle(.secondary) }
        }
        .frame(minHeight: 36).contentShape(.rect)
        .accessibilityElement(children: .combine)
        .accessibilityAddTraits(c.id == chosen ? .isSelected : [])
    }

    private var days: [(title: String, conversations: [Core.Conversation])] {
        let calendar = Calendar.current, now = Date.now
        let groups = Dictionary(grouping: found) { c -> Int in
            let days = calendar.dateComponents([.day], from: calendar.startOfDay(for: c.updatedAt.date), to: now).day ?? 0
            return days < 1 ? 0 : days < 2 ? 1 : days < 7 ? 2 : days < 30 ? 3 : 4
        }
        return groups.sorted { $0.key < $1.key }.map { (["Aujourd'hui", "Hier", "7 derniers jours", "30 derniers jours", "Plus anciennes"][$0.key], $0.value) }
    }
}
