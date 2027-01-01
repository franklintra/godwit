import GodwitKit
import SwiftUI

/// How much mail this device keeps, for all the accounts together: the choice,
/// what it takes, and the one move from the first version's 3 months to 6.
@MainActor @Observable
final class KeptRange {
    static let shared = KeptRange()

    /// What the mail takes now, without the images and the files, which have their own limits.
    private(set) var stored: Int?
    private(set) var rate: KeptMail.Rate?
    private(set) var isBusy = false

    private let defaults = UserDefaults.standard
    private static let moving = "keptMail.moving", rates = "keptMail.rate", changed = "keptMail.changed"
    private var model: AppModel { .shared }

    /// The accounts that had 3 months go to 6, at the first start that can do
    /// it. Those that remain after a failure are tried again; no other ever is.
    func moveOnce() async {
        guard let accounts = try? await model.engine.listAccounts() else { return }
        var left: [Int]
        if let kept = defaults.array(forKey: Self.moving) as? [Int] { left = kept } else {
            left = KeptMail.toMove(accounts)
            if !left.isEmpty { await remember() }
            defaults.set(left, forKey: Self.moving)
        }
        let todo = Set(left).intersection(KeptMail.toMove(accounts))
        guard !left.isEmpty else { return }
        left = []
        for id in todo { do { try await set(id, KeptMail.standard) } catch { left.append(id) } }
        defaults.set(left, forKey: Self.moving)
        await model.syncNow(Array(todo.subtracting(left)))
    }

    /// The user chose a range: the move has nothing more to say.
    func chosen(_ account: Int) {
        let left = defaults.array(forKey: Self.moving) as? [Int] ?? []
        if left.contains(account) { defaults.set(left.filter { $0 != account }, forKey: Self.moving) }
    }

    /// Gives every account the same range; returns what went wrong.
    func choose(_ months: Int) async -> String {
        isBusy = true
        defer { isBusy = false }
        await remember()
        var done: [Int] = [], problem = ""
        for account in model.accounts where KeptMail.takesRange(account) {
            chosen(account.id)
            do {
                try await set(account.id, months)
                done.append(account.id)
            } catch { problem = "\(account.shownName) : \(EngineMessage.text(error))" }
        }
        Task { await model.syncNow(done) }
        return problem
    }

    private func set(_ id: Int, _ months: Int) async throws {
        var patch = Core.AccountPatch()
        patch.sync = .months(months)
        _ = try await model.engine.updateAccount(id: id, p: patch)
    }

    // MARK: The space

    /// Measures what is stored. For a day after a change, and until each account
    /// had its first sync, the mail is still on its way: the last good rate serves.
    func measure() async {
        let folder = URL.applicationSupportDirectory.appending(path: "Godwit")
        let bytes = await Task.detached(priority: .utility) { StorageSettings.usage(of: folder) - StorageSettings.usage(of: folder.appending(path: "cache")) }.value
        stored = bytes
        let accounts = model.accounts.filter(KeptMail.takesRange)
        let now = KeptMail.Rate(bytes: bytes, accounts: accounts.map { a in (range: a.sync, messages: model.folders[a.id]?.reduce(0) { $0 + $1.total } ?? 0) })
        let old = defaults.data(forKey: Self.rates).flatMap { try? JSONDecoder().decode(KeptMail.Rate.self, from: $0) }
        let moves = Date.now.timeIntervalSince(defaults.object(forKey: Self.changed) as? Date ?? .distantPast) < 24 * 3600
        if moves || accounts.contains(where: model.sync.isFirstSync) { rate = old ?? now } else {
            rate = now
            defaults.set(try? JSONEncoder().encode(now), forKey: Self.rates)
        }
    }

    /// Before a change: what a month takes, while the range still says how many there are.
    private func remember() async {
        await measure()
        if let rate { defaults.set(try? JSONEncoder().encode(rate), forKey: Self.rates) }
        defaults.set(Date.now, forKey: Self.changed)
    }
}

/// « Courrier gardé sur cet iPhone », in Réglages › Stockage.
struct KeptMailSection: View {
    @Binding var failure: String
    @Environment(AppModel.self) private var model
    @State private var asksAll = false
    private var range: KeptRange { .shared }

    var body: some View {
        let accounts = model.accounts.filter(KeptMail.takesRange), current = KeptMail.common(accounts)
        Section {
            ForEach(KeptMail.choices, id: \.self) { months in
                Button { if months == 0 { asksAll = true } else { choose(months) } } label: {
                    HStack {
                        Text(verbatim: title(months)).foregroundStyle(Color.primary)
                        Spacer(minLength: 8)
                        if months > 0, let stored = range.stored, let rate = range.rate {
                            Text("environ \(Int64(rate.bytes(months: months, stored: stored)), format: .byteCount(style: .file))").foregroundStyle(.secondary)
                        }
                        Image(systemName: "checkmark").fontWeight(.semibold).opacity(months == current ? 1 : 0).accessibilityHidden(true)
                    }
                }
                .disabled(months == current)
                .accessibilityAddTraits(months == current ? .isSelected : [])
            }
            .disabled(range.isBusy || accounts.isEmpty)
        } header: { Text("Courrier gardé sur cet \(PairingUI.device)") } footer: {
            Text(verbatim: footer(isMixed: current == nil && accounts.count > 1, hasExchange: accounts.contains { $0.receiving.protocol == "ews" }))
        }
        .confirmationDialog("Garder tout le courrier ?", isPresented: $asksAll, titleVisibility: .visible) {
            Button("Tout garder") { choose(0) }
            Button("Annuler", role: .cancel) {}
        } message: {
            Text("Godwit télécharge tout le courrier de tous vos comptes. Cela peut durer des heures et prendre plusieurs gigaoctets. Raccourcir la durée plus tard ne libère pas cette place.")
        }
    }

    private func title(_ months: Int) -> String { months == 0 ? "Tout" : "\(months) mois" }

    private func footer(isMixed: Bool, hasExchange: Bool) -> String {
        var out: [String] = []
        if isMixed { out.append("Vos comptes ont des durées différentes : un choix ici les remplace toutes.") }
        out.append("Raccourcir la durée n'efface rien de ce qui est déjà ici. Les messages plus anciens restent sur le serveur et se chargent quand vous descendez dans une liste.")
        if hasExchange { out.append("Pour un compte Exchange déjà ajouté, allonger la durée ne télécharge pas les anciens messages d'avance.") }
        out.append("Chaque compte peut avoir sa propre durée, dans ses réglages.")
        return out.joined(separator: " ")
    }

    private func choose(_ months: Int) { Task { failure = await range.choose(months) } }
}
