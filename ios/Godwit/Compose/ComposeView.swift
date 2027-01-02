import GodwitKit
import SwiftUI

/// The sheet a mail is written in, as Mail's. It can shrink to its title, so
/// that the mail behind it can be read, and a draft is stored as it changes.
struct ComposeView: View {
    let request: ComposeRequest
    /// In a window of its own, not in a sheet over the mail.
    var isWindow = false

    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var phase
    @Environment(\.supportsMultipleWindows) private var hasWindows
    @Environment(\.openWindow) private var openWindow
    @State private var session: DraftSession?
    @State private var isLeaving = false
    @State private var showsCopies = false
    @State private var source: AttachmentSource?
    @State private var isPickingTime = false
    /// Something is held over the mail.
    @State private var isTargeted = false
    @FocusState private var focus: ComposeFocus?

    var body: some View {
        NavigationStack {
            Group {
                switch session?.phase ?? .loading {
                case .loading: ProgressView("Préparation du message…").frame(maxWidth: .infinity, maxHeight: .infinity)
                case .failed(let why): ContentUnavailableView("Le message ne s'ouvre pas", systemImage: "exclamationmark.triangle", description: Text(verbatim: why))
                case .gone: ContentUnavailableView("Ce brouillon n'existe plus", systemImage: "trash", description: Text("Il a été envoyé ou supprimé sur un autre appareil."))
                case .ready: if let session { form(session) }
                }
            }
            .navigationTitle(Text(verbatim: title))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { toolbar }
        }
        .presentationDetents([.large, Router.titleOnly], selection: detent)
        .presentationBackgroundInteraction(.enabled(upThrough: Router.titleOnly))
        .presentationContentInteraction(.scrolls)
        .presentationDragIndicator(.visible)
        .presentationSizing(.page)
        .interactiveDismissDisabled()
        // The engine answers nothing before it is ready.
        .task(id: model.state == .ready) {
            guard model.state == .ready, session == nil else { return }
            let opened = await OpenDrafts.shared.session(for: request, model)
            // The sheet went meanwhile.
            if Task.isCancelled { await OpenDrafts.shared.leave(opened); return }
            session = opened
            if !isWindow { router.writes = opened }
        }
        // Ended in another window.
        .onChange(of: session?.hasEnded) { _, now in
            guard now == true, session?.phase == .ready else { return }
            Task {
                // The view that ended it closes by itself first, and another sheet can have taken the place since.
                try? await Task.sleep(for: .milliseconds(400))
                if isCurrent { close() }
            }
        }
        .onChange(of: detent.wrappedValue) { _, now in if now == Router.titleOnly { focus = nil } }
        .onChange(of: focus) { _, now in if now != nil { detent.wrappedValue = .large } }
        .onChange(of: phase) { _, now in if now != .active { session?.saveInBackground() } }
        .onChange(of: model.draftChanges) { Task { await session?.checkElsewhere() } }
        .onDisappear {
            // Only when the sheet is over, not when a camera covers it. A window's end is Windows' to tell.
            guard let session, !isWindow, !isCurrent else { return }
            if router.writes === session { router.writes = nil }
            Task { await OpenDrafts.shared.leave(session) }
        }
    }

    private func close(isDone: Bool = false) {
        if isWindow { Windows.shared.close(router, isDone: isDone) } else { dismiss() }
    }

    /// Takes the draft as it is to a window of its own.
    private func moveToWindow(_ session: DraftSession) {
        session.commitTyped()
        OpenDrafts.shared.move(session)
        openWindow(id: WindowID.draft, value: DraftWindow(draft: session.draft.id))
        close()
    }

    /// The router's: a notification shrinks the sheet to show its mail. Once
    /// another mail has taken its place, it is the other sheet's.
    private var detent: Binding<PresentationDetent> {
        Binding {
            if case .compose(let next) = router.sheet, next.id != request.id { Router.titleOnly } else { router.composeDetent }
        } set: { if isCurrent { router.composeDetent = $0 } }
    }
    private var isCurrent: Bool { isWindow || router.sheet?.id == request.id.uuidString }

    private var title: String {
        let subject = session?.subject.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return subject.isEmpty ? "Nouveau message" : subject
    }

    /// As in Mail: an answer starts in its text, a new mail with its recipient.
    private func firstField(_ session: DraftSession) -> ComposeFocus? {
        guard session.phase == .ready else { return nil }
        if case .draft = request.start { return nil }
        return session.recipients.isEmpty ? .to : session.subject.isEmpty ? .subject : .body
    }

    // MARK: Toolbar

    @ToolbarContentBuilder private var toolbar: some ToolbarContent {
        ToolbarItem(placement: .cancellationAction) {
            Button("Annuler", role: .cancel, action: cancel)
                .keyboardShortcut(.cancelAction)
                .disabled(session?.isSending == true)
                .confirmationDialog("Enregistrer ce brouillon ?", isPresented: $isLeaving) {
                    Button("Supprimer le brouillon", role: .destructive) { Task { if await session?.discard() == true { close() } } }
                    Button("Enregistrer le brouillon") { Task { await leave() } }
                }
        }
        if let session, session.phase == .ready {
            if hasWindows, !isWindow {
                ToolbarItem(placement: .topBarLeading) {
                    Button("Ouvrir dans une nouvelle fenêtre", systemImage: "macwindow.badge.plus") { moveToWindow(session) }.disabled(session.isLocked || !session.incoming.isEmpty)
                }
            }
            ToolbarItem(placement: .topBarTrailing) { AttachMenu(session: session, source: $source) }
            ToolbarSpacer(.fixed, placement: .topBarTrailing)
            ToolbarItem(placement: .topBarTrailing) { SendButton(session: session, send: { send(session, at: $0) }, isPicking: $isPickingTime) }
        }
    }

    private func cancel() {
        guard let session, session.phase == .ready else { close(); return }
        if session.isTouched { isLeaving = true } else { Task { await leave() } }
    }

    private func leave() async {
        guard let session else { return }
        guard session.incoming.isEmpty else {
            session.notice = .init(title: "Pièces jointes en cours", message: "Attendez la fin de l'ajout pour garder le brouillon avec elles.")
            return
        }
        if await session.leave() { close() } else { session.sayUnsaved("Le brouillon n'est pas enregistré") }
    }

    private func send(_ session: DraftSession, at time: Date?) {
        Task {
            await session.send(at: time) {
                let draft = session.draft, router = isWindow ? Router.shared : router
                close(isDone: true)
                Task { await Outgoing.sent(draft, at: time, model: model, router: router) }
            }
        }
    }

    // MARK: Fields

    private func form(_ session: DraftSession) -> some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 0) {
                banners(session)
                WitUndoLine(session: session)
                fields(session).disabled(session.isLocked)
                BodyEditor(session: session, focus: $focus)
                    .padding(.horizontal, 11) // the text view's own margin makes it 16
                    .padding(.top, 8)
                    .disabled(session.isSending || session.isWithWit || session.isHeld)
                    .modifier(ImagePaste { images in Task { for image in images { await session.attach(image.file) } } })
                AttachmentRows(session: session)
                QuoteSection(session: session)
            }
        }
        .scrollDismissesKeyboard(.interactively)
        .onDrop(of: [.item, .text, .url], isTargeted: $isTargeted) { items in
            guard !session.isLocked else { return false }
            Task { await session.take(items) }
            return true
        }
        .overlay {
            if isTargeted { RoundedRectangle(cornerRadius: 20).strokeBorder(.tint, lineWidth: 3).padding(6).allowsHitTesting(false).accessibilityHidden(true) }
        }
        .task { focus = firstField(session) }
        .modifier(AttachmentPickers(session: session, source: $source))
        .sheet(isPresented: $isPickingTime) { SendLaterSheet(start: session.draft.scheduledFor) { send(session, at: $0) } }
        .background { shortcuts(session) }
        .alert(session.notice?.title ?? "", isPresented: Binding { session.notice != nil } set: { if !$0 { session.notice = nil } }, presenting: session.notice) { notice in
            if let proceed = notice.proceed {
                Button(proceed.label) { proceed.action() }
                Button("Annuler", role: .cancel) {}
            } else {
                Button("OK", role: .cancel) {}
            }
        } message: { Text(verbatim: $0.message) }
    }

    @ViewBuilder private func fields(_ session: DraftSession) -> some View {
        @Bindable var session = session
        recipients("À :", .to, $session.to, session)
        if copies(session) {
            recipients("Cc :", .cc, $session.cc, session)
            recipients("Cci :", .bcc, $session.bcc, session)
            SenderRows(session: session)
        } else {
            Button { showsCopies = true; focus = .cc } label: {
                HStack(spacing: 8) {
                    Text("Cc/Cci, De :").foregroundStyle(.secondary)
                    if session.isHidden { Image(systemName: "theatermasks").accessibilityLabel("Adresse masquée") }
                    Text(verbatim: session.draft.masked ? "Adresse masquée" : Addresses.key(session.draft.from)).lineLimit(1).truncationMode(.middle)
                    Spacer(minLength: 0)
                }
                .padding(.horizontal)
                .frame(minHeight: 44)
                .contentShape(.rect)
            }
            .buttonStyle(.plain)
            Divider().padding(.leading)
        }
        if !session.draft.replyTo.isEmpty, !session.isHidden {
            HStack(spacing: 8) {
                Text("Répondre à :").foregroundStyle(.secondary)
                Text(verbatim: session.draft.replyTo).lineLimit(1).truncationMode(.middle)
            }
            .padding(.horizontal)
            .frame(minHeight: 44)
            Divider().padding(.leading)
        }
        if let extras = DraftExtras(session.draft) { ExtraRows(extras: extras) }
        HStack(spacing: 8) {
            Text("Objet :").foregroundStyle(.secondary)
            TextField(text: $session.subject) { Text("Objet") }
                .labelsHidden()
                .focused($focus, equals: .subject)
                .submitLabel(.next)
                .onSubmit { focus = .body }
                .onKeyPress(keys: [.tab], phases: .down) { move(from: .subject, by: $0.modifiers.contains(.shift) ? -1 : 1) }
        }
        .padding(.horizontal)
        .frame(minHeight: 44)
        Divider().padding(.leading)
    }

    private func recipients(_ label: LocalizedStringKey, _ row: ComposeFocus, _ list: Binding<[String]>, _ session: DraftSession) -> some View {
        RecipientRow(label: label, row: row, list: list, session: session, focus: $focus) { _ = move(from: row, by: $0) } accessory: {}
    }

    /// The rows stay once one of them holds something.
    private func copies(_ session: DraftSession) -> Bool {
        showsCopies || !session.cc.isEmpty || !session.bcc.isEmpty || session.senderProblem != nil
    }

    private func move(from row: ComposeFocus, by step: Int) -> KeyPress.Result {
        guard let session else { return .ignored }
        let rows: [ComposeFocus] = copies(session) ? [.to, .cc, .bcc, .subject, .body] : [.to, .subject, .body]
        guard let i = rows.firstIndex(of: row), rows.indices.contains(i + step) else { return .handled }
        focus = rows[i + step]
        return .handled
    }

    // MARK: State

    @ViewBuilder private func banners(_ session: DraftSession) -> some View {
        if session.saver?.status == .conflict {
            switch session.clash {
            case .changed:
                banner("Ce brouillon a été modifié ailleurs", "Gardez ce que vous voyez ici, ou prenez l'autre version.") {
                    Button("Garder ma version") { Task { await session.resolve(keepMine: true) } }
                    Button("Prendre l'autre") { Task { await session.resolve(keepMine: false) } }
                }
            case .sending, .gone:
                banner(session.clash == .gone ? "Ce brouillon n'existe plus" : "Un autre appareil envoie ce brouillon", "Vos derniers changements n'y sont pas. Vous pouvez les garder dans un autre brouillon.") {
                    Button("Garder à part") { Task { await session.keepApart() } }
                    Button("Abandonner") { Task { await session.resolve(keepMine: false) } }
                }
            }
        } else if session.isHeld {
            banner("Ce message part d'un autre appareil", "\(HeldDraft.words(session.draft)). Vous pouvez le lire ici, et le reprendre pour le modifier.") {
                Button("Reprendre ici") { Task { await session.takeBack() } }.disabled(session.isTakingBack)
                if session.isTakingBack { ProgressView() }
            }
        } else if let failure = session.saver?.failure {
            banner("Le brouillon n'est pas enregistré", ComposeError.text(failure)) {
                Button("Réessayer") { Task { await session.saver?.flush() } }
            }
        }
        if !session.warning.isEmpty { banner("Il manque des fichiers", session.warning) {} }
        if session.draft.fromProgram {
            if !session.isWitsOnly {
                let writer = session.draft.program.isEmpty ? "un programme" : session.draft.program
                Label { Text(verbatim: "Écrit par \(writer). Relisez avant d'envoyer.") } icon: { Image(systemName: "pencil.and.scribble").foregroundStyle(.tint) }
                    .font(.subheadline.weight(.medium))
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal).padding(.vertical, 12)
                    .background(.tint.opacity(0.12), in: .rect(cornerRadius: 12))
                    .padding([.horizontal, .top])
            }
        }
    }

    private func banner(_ title: LocalizedStringKey, _ text: String, @ViewBuilder actions: () -> some View) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Label(title, systemImage: "exclamationmark.triangle.fill").font(.headline)
            Text(verbatim: text).font(.subheadline)
            HStack { actions() }.buttonStyle(.bordered)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding()
        .background(.orange.opacity(0.15), in: .rect(cornerRadius: 12))
        .padding([.horizontal, .top])
    }

    /// ⌘Return and ⇧⌘D, as in Mail on the Mac.
    private func shortcuts(_ session: DraftSession) -> some View {
        Group {
            Button("Envoyer") { send(session, at: nil) }.keyboardShortcut(.return)
            Button("Envoyer") { send(session, at: nil) }.keyboardShortcut("d", modifiers: [.command, .shift])
        }
        .opacity(0)
        .accessibilityHidden(true)
    }
}

/// The header fields and the read receipt that a program put on the draft, as the desktop shows them: to read, not to change.
private struct ExtraRows: View {
    let extras: DraftExtras

    var body: some View {
        if extras.readReceipt {
            Text("Demande un accusé de lecture")
                .foregroundStyle(.secondary)
                .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
                .padding(.horizontal)
            Divider().padding(.leading)
        }
        if !extras.headers.isEmpty {
            DisclosureGroup {
                VStack(alignment: .leading, spacing: 8) {
                    Text("Un programme les a ajoutés. Les destinataires peuvent les lire.").foregroundStyle(.secondary)
                    ForEach(Array(extras.headers.enumerated()), id: \.offset) { _, header in
                        Text(verbatim: "\(header.name): \(header.value)").monospaced().textSelection(.enabled)
                    }
                }
                .font(.footnote)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.bottom, 8)
            } label: {
                Text(verbatim: extras.title).foregroundStyle(.secondary).frame(minHeight: 44)
            }
            .padding(.horizontal)
            Divider().padding(.leading)
        }
    }
}

/// ⌘V of an image in the text joins it. iOS 26 has no such command: there the
/// paperclip's menu does it.
private struct ImagePaste: ViewModifier {
    let paste: ([PickedImage]) -> Void

    func body(content: Content) -> some View {
        if #available(iOS 27, *) { content.pasteDestination(for: PickedImage.self, action: paste) } else { content }
    }
}
