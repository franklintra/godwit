import GodwitKit
import SwiftUI

/// A row of a mail list, with every word it shows: the view only lays it out.
struct MailRow: Identifiable, Hashable, Sendable, DatedRow {
    struct Chip: Hashable, Sendable { var id: Int; var name: String; var color: String; var icon: String }
    struct Note: Hashable, Sendable { var symbol: String; var text: String; var urgent = false }

    var target: MailTarget
    var who: String
    var subject: String
    var snippet: String
    var date: Int
    var time: String
    var count = 1
    var unread = 0
    /// How many of its messages have a star.
    var starred = 0
    var hasAttachments = false
    /// It holds a calendar invitation.
    var isInvitation = false
    /// It waited in « En attente » and came back.
    var isBack = false
    var chips: [Chip] = []
    /// What a view says of it: an answer awaited, a date to answer by.
    var note: Note?
    /// Where a search's result is: « Archives · iCloud ».
    var place = ""

    var id: MailRowID { target.id }
    /// What a tap opens; nil for a message the engine has in no conversation.
    var opens: Router.Place? { target.threadID == 0 ? nil : .init(thread: target.threadID, message: target.message?.id) }
    var listDate: Int { date }
    var listID: Int { target.message?.id ?? target.threadID }
}

extension MailRow.Chip {
    init(_ label: Core.Label) { self.init(id: label.id, name: label.name, color: label.color, icon: label.icon) }
}

/// What rows are made with, taken from the model once per read.
struct MailRowMaker: Sendable {
    let text: ListText
    let labels: [Int: Core.Label]
    let folders: [Int: Core.Folder]
    let accounts: [Int: String]

    @MainActor init(_ model: AppModel) {
        text = ListText()
        labels = Dictionary(uniqueKeysWithValues: model.labels.map { ($0.id, $0) })
        folders = Dictionary(uniqueKeysWithValues: model.folders.values.joined().map { ($0.id, $0) })
        accounts = Dictionary(uniqueKeysWithValues: model.accounts.map { ($0.id, $0.shownName) })
    }

    func row(_ t: Core.ThreadSummary, _ applied: [Core.AppliedLabel]) -> MailRow {
        MailRow(
            target: MailTarget(threadID: t.id, accountID: t.accountID),
            who: t.participants.joined(separator: ", "), subject: subject(t.subject), snippet: t.snippet,
            date: Int(t.lastDate.seconds), time: text.time(t.lastDate.date),
            count: t.count, unread: t.unread, starred: t.flagged, hasAttachments: t.hasAttachments, isInvitation: t.invitation, isBack: !t.returned.isZero, chips: chips(applied))
    }

    func row(_ v: Core.ViewRow, _ applied: [Core.AppliedLabel]) -> MailRow {
        MailRow(
            target: MailTarget(threadID: v.id, accountID: v.accountID),
            who: v.participants.joined(separator: ", "), subject: subject(v.subject), snippet: v.snippet,
            date: Int(v.lastDate.seconds), time: text.time(v.lastDate.date),
            count: v.count, unread: v.unread, starred: v.flagged, hasAttachments: v.hasAttachments, isInvitation: v.invitation, isBack: !v.returned.isZero, chips: chips(applied), note: note(v))
    }

    /// One message: sent mail shows who it went to.
    func row(_ m: Core.MessageSummary, _ applied: [Core.AppliedLabel], place: Bool = false) -> MailRow {
        let folder = folders[m.folderID]
        // The engine sorts one that came back by then (core's listed), and leaves its date as it was.
        let date = m.returned.isZero ? m.date : max(m.date, m.returned)
        let to = m.to.isEmpty ? "(Aucun destinataire)" : m.to.map(ListText.sender).joined(separator: ", ")
        var row = MailRow(
            target: MailTarget(threadID: m.threadID, accountID: folder?.accountID ?? 0, message: m),
            who: folder?.role == "sent" ? "À : \(to)" : m.fromName.isEmpty ? ListText.sender(m.from) : m.fromName,
            subject: subject(m.subject), snippet: m.snippet,
            date: Int(date.seconds), time: text.time(date.date),
            unread: m.flags.contains(#"\Seen"#) || folder?.role == "sent" ? 0 : 1, starred: m.flags.contains(#"\Flagged"#) ? 1 : 0,
            hasAttachments: m.hasAttachments, isInvitation: m.invitation, isBack: !m.returned.isZero, chips: chips(applied))
        if place, let folder {
            row.place = [folder.shownName, accounts.count > 1 ? accounts[folder.accountID] : nil].compactMap(\.self).joined(separator: " · ")
        }
        return row
    }

    func subject(_ s: String) -> String { s.isEmpty ? "(Sans objet)" : s }

    private func chips(_ applied: [Core.AppliedLabel]) -> [MailRow.Chip] {
        applied.compactMap { a in labels[a.labelID].map(MailRow.Chip.init) }
    }

    private func note(_ v: Core.ViewRow) -> MailRow.Note? {
        if let d = v.deadline, !d.date.isEmpty {
            if d.overdue { return .init(symbol: "calendar.badge.exclamationmark", text: "Réponse en retard", urgent: true) }
            let day = (try? Date(d.date, strategy: .iso8601.year().month().day())).map { $0.formatted(.dateTime.day().month(.wide).locale(ListText.french)) } ?? d.date
            return .init(symbol: "calendar", text: "Répondre avant le \(day)\(d.time.isEmpty ? "" : " à \(d.time)")")
        }
        switch v.status {
        case "unreplied": return .init(symbol: "arrowshape.turn.up.left", text: v.newReply ? "Nouvelle réponse" : "Non répondu")
        case "waiting": return .init(symbol: "clock", text: "Sans réponse depuis \(v.waitingDays) \(v.waitingDays > 1 ? "jours" : "jour")")
        default: return v.manual ? .init(symbol: "plus", text: "Ajouté à la main") : nil
        }
    }
}

/// Reads pages of rows with their labels, off the main thread: one call for
/// the page and one for all its labels.
struct MailReader: Sendable {
    let engine: Engine
    let make: MailRowMaker

    @MainActor init(_ model: AppModel) { (engine, make) = (model.engine, MailRowMaker(model)) }

    func page(_ list: MailRangeKey, cursor: String, limit: Int) async throws -> (rows: [MailRow], cursor: String) {
        if list.flat {
            let page = try await engine.listMessages(v: list.view, cursor: cursor, limit: limit)
            return (try await rows(page.items), page.nextCursor)
        }
        let page = try await engine.listThreads(v: list.view, cursor: cursor, limit: limit)
        return (try await rows(page.items), page.nextCursor)
    }

    /// The first `want` rows of a list, at least one page.
    func start(_ list: MailRangeKey, want: Int, page size: Int) async throws -> LoadedRange<MailRow> {
        var range = LoadedRange<MailRow>()
        repeat {
            // 200 is the most the engine gives at once (clampLimit).
            let next = try await page(list, cursor: range.cursor, limit: min(200, max(size, want - range.rows.count)))
            range.append(next.rows, cursor: next.cursor)
        } while !range.isComplete && range.rows.count < want
        return range
    }

    func changed(_ list: MailRangeKey, ids: [Int]) async throws -> [MailRow] {
        try await rows(try await engine.threadRows(v: list.view, ids: ids))
    }

    func rows(_ threads: [Core.ThreadSummary]) async throws -> [MailRow] {
        guard !threads.isEmpty else { return [] }
        let labels = try await engine.threadLabels(threadIDs: threads.map(\.id))
        return threads.map { make.row($0, labels[$0.id] ?? []) }
    }

    func rows(_ messages: [Core.MessageSummary], place: Bool = false) async throws -> [MailRow] {
        guard !messages.isEmpty else { return [] }
        let labels = try await engine.messageLabels(ids: messages.map(\.id))
        return messages.map { make.row($0, labels[$0.id] ?? [], place: place) }
    }

    func rows(_ view: [Core.ViewRow]) async throws -> [MailRow] {
        guard !view.isEmpty else { return [] }
        let labels = try await engine.threadLabels(threadIDs: view.map(\.id))
        return view.map { make.row($0, labels[$0.id] ?? []) }
    }

    /// A view's groups, each with as many rows as `want` has for it.
    func groups(view id: Int, want: [String: Int]) async throws -> [MailGroup] {
        var out: [MailGroup] = []
        for g in try await engine.viewContents(id: id, limit: 50).groups {
            var items = g.items, cursor = g.nextCursor
            while !cursor.isEmpty, items.count < want[g.id] ?? 0 {
                let next = try await engine.viewGroupPage(id: id, groupID: g.id, cursor: cursor, limit: 200)
                items += next.items
                cursor = next.nextCursor
            }
            out.append(MailGroup(id: g.id, name: g.name.isEmpty ? "Autres" : g.name, total: g.total, rows: try await rows(items), cursor: cursor))
        }
        return out
    }
}

/// A group of one of the user's views.
struct MailGroup: Identifiable, Equatable, Sendable {
    var id: String
    var name: String
    var total: Int
    var rows: [MailRow]
    var cursor: String
}

/// One list of the engine: a mailbox is made of one or of several.
struct MailRangeKey: Hashable, Sendable {
    var view: Core.View
    /// 0 for a list of every account.
    var account = 0
    /// Single messages, not conversations: sent mail shows each message and who
    /// it went to, and so does every list when the user does not group them.
    var flat = false
}
