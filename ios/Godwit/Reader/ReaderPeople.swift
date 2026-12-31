import GodwitKit
import SwiftUI

/// The sender's image, else their initials.
struct ReaderAvatar: View {
    let name: String
    let image: UIImage?
    @ScaledMetric(relativeTo: .headline) private var side = 40

    private var initials: String {
        let words = name.split { !$0.isLetter && !$0.isNumber }
        return words.prefix(2).compactMap(\.first).map(String.init).joined().uppercased()
    }

    var body: some View {
        Group {
            if let image { Image(uiImage: image).resizable().scaledToFill() } else {
                Text(verbatim: initials.isEmpty ? "?" : initials)
                    .font(.system(size: side * 0.4, weight: .medium, design: .rounded))
                    .foregroundStyle(.white)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(Color(.systemGray).gradient)
            }
        }
        .frame(width: side, height: side)
        .clipShape(.circle)
        .accessibilityHidden(true)
    }
}

/// Who wrote a mail and to whom, in full: each address copies, or starts a mail.
struct ReaderDetails: View {
    let mail: ReaderMail
    let talk: ReaderConversation
    let compose: (ComposeRequest) -> Void
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            List {
                section("De", [mail.summary.from], name: mail.summary.fromName)
                if let via = mail.summary.via, !via.senderEmail.isEmpty { section("Écrit par", ["\(via.senderName) <\(via.senderEmail)>"]) }
                section("À", mail.summary.to)
                section("Cc", mail.summary.cc)
                section("Répondre à", ReaderText.addresses(mail.message?.replyTo ?? ""))
                Section {
                    LabeledContent("Date") { Text(verbatim: ReaderWords.full(mail.summary.sentAt.date)) }
                    if model.accounts.count > 1, let account = model.account(talk.account(of: mail)) {
                        LabeledContent("Compte") { Text(verbatim: account.email) }
                    }
                }
                if let n = mail.message?.trackersBlocked, n > 0 {
                    Section {
                        Label(ReaderWords.count(n, "traqueur bloqué", "traqueurs bloqués"), systemImage: "eye.slash")
                    } footer: {
                        Text("Les pixels espions préviennent l'expéditeur quand vous ouvrez un e-mail. Godwit les bloque toujours.")
                    }
                }
            }
            .navigationTitle("Détails")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("OK", role: .close) { dismiss() } } }
        }
        .presentationDetents([.medium, .large])
    }

    private func section(_ title: LocalizedStringKey, _ headers: [String], name: String = "") -> some View {
        ReaderAddresses(title: title, headers: headers, name: name) { header in
            var request = ComposeRequest.new(accountID: talk.account(of: mail))
            request.to = [header]
            compose(request)
        }
    }
}

/// The addresses of one header, each with what can be done with it.
struct ReaderAddresses: View {
    let title: LocalizedStringKey
    let headers: [String]
    /// The one address's name, when the header has none or another one.
    var name = ""
    let write: (String) -> Void

    var body: some View {
        if !headers.isEmpty {
            Section(title) {
                ForEach(Array(headers.enumerated()), id: \.offset) { _, header in row(ReaderText.Address(header), header) }
            }
        }
    }

    private func row(_ a: ReaderText.Address, _ header: String) -> some View {
        let shown = name.isEmpty ? a.shown : name
        return Menu {
            Button("Copier l'adresse", systemImage: "doc.on.doc") { UIPasteboard.general.string = a.address }
            Button("Nouveau message", systemImage: "square.and.pencil") { write(header) }
        } label: {
            VStack(alignment: .leading) {
                Text(verbatim: shown).foregroundStyle(.primary)
                if shown != a.address { Text(verbatim: a.address).font(.subheadline).foregroundStyle(.secondary) }
            }
            .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
            .contentShape(.rect)
        }
        .tint(.primary)
    }
}

/// What the checks say of the sender, and the user's own judgement over it.
struct ReaderSecurity: View {
    let mail: ReaderMail
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var failure: String?

    private let choices = [
        ("manual_safe", "Marquer comme sûr", "checkmark.circle"),
        ("manual_suspicious", "Marquer comme suspect", "exclamationmark.triangle"),
        ("manual_warning", "Marquer comme menace", "exclamationmark.octagon"),
        ("", "Rétablir l'analyse automatique", "arrow.counterclockwise"),
    ]

    var body: some View {
        NavigationStack {
            List {
                if let verdict = ReaderVerdict(mail.security, settings: model.settings) {
                    Section {
                        Label { Text(verbatim: verdict.title).font(.headline) } icon: { Image(systemName: verdict.icon).foregroundStyle(verdict.color) }
                        Text(verbatim: verdict.detail)
                    }
                }
                Section {
                    ForEach(choices, id: \.0) { reason, title, icon in
                        Button { classify(reason) } label: {
                            HStack {
                                Label(title, systemImage: icon)
                                Spacer()
                                if !reason.isEmpty, mail.security.reason == reason { Image(systemName: "checkmark").accessibilityLabel("Choisi") }
                            }
                        }
                    }
                } footer: { if let failure { Text(verbatim: failure).foregroundStyle(.red) } }
            }
            .navigationTitle("Sécurité")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("OK", role: .close) { dismiss() } } }
        }
        .presentationDetents([.medium, .large])
    }

    private func classify(_ reason: String) {
        Task {
            // The conversation reads itself again on the engine's event.
            do { try await model.engine.setMessageSecurity(messageIDs: [mail.id], reason: reason); dismiss() } catch { failure = ReaderWords.sentence(error) }
        }
    }
}

/// The masked address a mail came through: who writes to it, and its switch.
struct ReaderMasked: View {
    let address: String
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @State private var site: Core.MaskedSite?
    @State private var masked: Core.MaskedAddress?
    @State private var missing = false
    @State private var busy = false
    @State private var failure: String?

    var body: some View {
        NavigationStack {
            List {
                Section {
                    Text(verbatim: address).textSelection(.enabled)
                    Button("Copier l'adresse", systemImage: "doc.on.doc") { UIPasteboard.general.string = address }
                }
                if let masked, let site {
                    Section {
                        LabeledContent("Reçus") { Text(verbatim: ReaderWords.count(masked.messages, "e-mail", "e-mails")) }
                        if !masked.last.isZero { LabeledContent("Dernier") { Text(verbatim: ReaderWords.long(masked.last.date)) } }
                        if !masked.senders.isEmpty {
                            LabeledContent("Qui écrit") { Text(verbatim: masked.senders.prefix(3).joined(separator: ", ") + (masked.senders.count > 3 ? " +\(masked.senders.count - 3)" : "")) }
                        }
                    }
                    Section {
                        if masked.aliasID != 0 {
                            Toggle(isOn: Binding { masked.enabled } set: { turn(masked, $0) }) { Text(masked.enabled ? "Adresse active" : "Adresse coupée") }
                                .disabled(busy)
                        } else {
                            // Apple gives no way to turn an address off from another app.
                            Button("Gérer chez Apple", systemImage: "arrow.up.forward.app") { openURL(URL(string: "https://account.apple.com/account/manage/section/privacy")!) }
                        }
                        Button("Voir les adresses de \(site.name)", systemImage: "eyeglasses") {
                            dismiss()
                            router.mailbox = .masked
                        }
                    } footer: {
                        if let failure { Text(verbatim: failure).foregroundStyle(.red) } else if masked.aliasID != 0 {
                            Text(masked.enabled ? "Coupez-la si elle reçoit du spam." : "Les e-mails qui lui sont envoyés ne vous parviennent plus.")
                        }
                    }
                } else if missing {
                    Text(verbatim: failure ?? "Godwit n'a pas encore d'autres informations sur cette adresse.").foregroundStyle(.secondary)
                } else { ProgressView() }
            }
            .navigationTitle("Adresse masquée")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("OK", role: .close) { dismiss() } } }
            .task { await load() }
        }
        .presentationDetents([.medium, .large])
    }

    private func load() async {
        do {
            for s in try await model.engine.maskedSites() {
                if let a = s.addresses.first(where: { $0.address == address }) { (site, masked) = (s, a); return }
            }
        } catch { failure = ReaderWords.sentence(error) }
        missing = true
    }

    private func turn(_ a: Core.MaskedAddress, _ on: Bool) {
        busy = true
        failure = nil
        Task {
            do { _ = try await model.engine.toggleSimpleLoginAlias(aliasID: a.aliasID, enabled: on) } catch { failure = ReaderWords.sentence(error) }
            await load()
            busy = false
        }
    }
}
