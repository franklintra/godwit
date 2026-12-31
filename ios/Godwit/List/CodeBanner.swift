import GodwitKit
import SwiftUI
import UniformTypeIdentifiers

/// The newest sign-in code or link, over the lists. It goes away once used or
/// closed, when its mail leaves the inbox (the engine stops listing it), and
/// fifteen minutes after it came (core/signincodes.go).
struct CodeBanner: View {
    @Environment(AppModel.self) private var model
    @Environment(\.openURL) private var openURL
    /// The mail of the last code used or closed: a relaunch does not offer it again.
    @AppStorage("signInCodeDone") private var done = 0
    @State private var copied = false
    @State private var expired = 0
    @State private var opening: Opening?

    private struct Opening: Identifiable { var url: URL; var host: String; var message: Int; var id: Int { message } }
    private static let life: TimeInterval = 15 * 60

    /// The newest code of an account that is not muted, as the desktop picks it.
    private var code: Core.SignInCode? {
        guard let c = model.codes.first(where: { model.settings.notifyNewMailDisabledAccounts[$0.accountID] != true }),
              c.messageID != done, c.messageID != expired, age(c) < Self.life,
              !c.code.isEmpty || ListText.safeLink(c.link) != nil else { return nil }
        return c
    }

    private func age(_ c: Core.SignInCode) -> TimeInterval { Date.now.timeIntervalSince(c.receivedAt.date) }

    var body: some View {
        if let code {
            card(code)
                .padding(.horizontal).padding(.vertical, 6)
                .transition(.move(edge: .top).combined(with: .opacity))
                .task(id: code.messageID) {
                    copied = false
                    try? await Task.sleep(for: .seconds(max(1, Self.life - age(code))))
                    if !Task.isCancelled { withAnimation { expired = code.messageID } }
                }
                .alert("Ouvrir ce lien ?", isPresented: Binding { opening != nil } set: { if !$0 { opening = nil } }, presenting: opening) { link in
                    Button("Ouvrir") {
                        openURL(link.url)
                        finish(link.message)
                    }
                    Button("Annuler", role: .cancel) {}
                } message: { link in Text("Il mène au site \(link.host).") }
        }
    }

    private func card(_ code: Core.SignInCode) -> some View {
        let link = ListText.safeLink(code.link)
        return HStack(spacing: 12) {
            Image(systemName: code.code.isEmpty ? "link" : "key.fill").foregroundStyle(.tint).accessibilityHidden(true)
            VStack(alignment: .leading, spacing: 1) {
                if code.code.isEmpty {
                    Text(verbatim: Self.kind(code.linkKind)).font(.headline).lineLimit(1)
                } else {
                    Text(verbatim: ListText.grouped(code: code.code)).font(.title3.monospaced().weight(.semibold)).lineLimit(1).minimumScaleFactor(0.6)
                        .accessibilityLabel("Code \(code.code.map(String.init).joined(separator: " "))")
                }
                Text(verbatim: [ListText.sender(code.from), code.code.isEmpty ? link?.host : nil].compactMap(\.self).joined(separator: " · "))
                    .font(.footnote).foregroundStyle(.secondary).lineLimit(1)
            }
            Spacer(minLength: 0)
            if !code.code.isEmpty {
                Button(copied ? "Copié" : "Copier", systemImage: copied ? "checkmark" : "doc.on.doc") { copy(code) }
                    .buttonStyle(.glassProminent).labelStyle(.titleOnly).disabled(copied)
            }
            if let link {
                let open = { opening = .init(url: link.url, host: link.host, message: code.messageID) }
                if code.code.isEmpty { Button("Ouvrir", action: open).buttonStyle(.glassProminent) }
                else { Button("Ouvrir le lien", systemImage: "arrow.up.right.square", action: open).labelStyle(.iconOnly).frame(minWidth: 44, minHeight: 44) }
            }
            Button("Fermer", systemImage: "xmark") { finish(code.messageID) }
                .labelStyle(.iconOnly).font(.footnote.weight(.semibold)).foregroundStyle(.secondary).buttonStyle(.plain).frame(minWidth: 44, minHeight: 44)
        }
        .padding(.leading, 16).padding(.trailing, 4).padding(.vertical, 6)
        .glassEffect(in: .rect(cornerRadius: 22))
    }

    private func copy(_ code: Core.SignInCode) {
        // It leaves the clipboard with the time it is of use. Universal Clipboard keeps it: the sign-in may be on the Mac.
        UIPasteboard.general.setItems([[UTType.utf8PlainText.identifier: code.code]], options: [.expirationDate: Date.now.addingTimeInterval(Self.life)])
        withAnimation { copied = true }
        Task {
            // « Copié » stays a moment, so that the tap is seen.
            try? await Task.sleep(for: .seconds(1))
            finish(code.messageID)
        }
    }

    private func finish(_ message: Int) { withAnimation { done = message } }

    private static func kind(_ kind: String) -> String {
        switch kind {
        case "confirm": "Lien de confirmation"
        case "reset": "Nouveau mot de passe"
        default: "Lien de connexion"
        }
    }
}
