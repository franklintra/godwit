import GodwitKit
import SwiftUI

/// « En attente » : the conversations that wait, the next to return first.
struct SnoozedListView: View {
    @Environment(AppModel.self) private var model
    @Environment(Router.self) private var router
    @Environment(\.windowWidth) private var width
    @Environment(\.scenePhase) private var phase
    @State private var rows: [MailRow] = []
    @State private var changing: MailRow?
    private var snoozes: Snoozes { .shared }

    /// « demain » is another day after midnight.
    private struct Reading: Hashable { var waiting: [Core.SnoozedThread]; var day: Date; var isActive: Bool }

    var body: some View {
        List { ForEach(rows) { row($0) } }
            .listStyle(.plain)
            .environment(\.showsAccount, model.accounts.count > 1)
            .overlay {
                if snoozes.waiting.isEmpty {
                    if !snoozes.isLoaded { ProgressView() } else if let problem = snoozes.problem {
                        ContentUnavailableView("Impossible d'afficher cette boîte", systemImage: "exclamationmark.triangle", description: Text(verbatim: problem))
                    } else {
                        ContentUnavailableView("Rien en attente", systemImage: "clock", description: Text("Mettez un message en attente : il quitte la boîte de réception et revient quand vous le voulez."))
                    }
                }
            }
            .navigationTitle(Text(verbatim: Mailbox.snoozed.title(model)))
            .refreshable { await model.syncAll(); await snoozes.refresh() }
            .task(id: Reading(waiting: snoozes.waiting, day: Calendar.current.startOfDay(for: .now), isActive: phase == .active)) { await read() }
            .onChange(of: rows.compactMap(\.opens), initial: true) { _, now in router.listed = now }
            .onChange(of: router.compactColumn) { _, column in if width == .compact, column != .detail { router.thread = nil } }
            .sheet(item: $changing) { row in
                SnoozeSheet(until: snoozes.until(row.target.threadID)) { until in
                    Task { await model.actions.perform(.snooze(until), on: [row.target], in: .snoozed) }
                }
            }
    }

    private func row(_ row: MailRow) -> some View {
        Button { if let place = row.opens { router.open(place) } } label: { MailRowView(row: row).equatable().contentShape(.rect) }
            .buttonStyle(.plain)
            .listRowBackground(router.thread == row.target.threadID && width == .regular ? Color.accentColor.opacity(0.15) : nil)
            .swipeActions(edge: .leading) { back(row).tint(.indigo) }
            .swipeActions(edge: .trailing, allowsFullSwipe: false) { change(row).tint(.teal) }
            .contextMenu { change(row); back(row) }
    }

    private func back(_ row: MailRow) -> some View {
        Button("Remettre dans la boîte de réception", systemImage: "tray.and.arrow.down") { Task { await model.actions.unsnooze([row.target.threadID]) } }
    }

    private func change(_ row: MailRow) -> some View {
        Button("Changer l'heure…", systemImage: "clock") { changing = row }
    }

    private func read() async {
        let waiting = snoozes.waiting
        do {
            let read = try await MailReader(model).rows(waiting.map(\.thread))
            withAnimation {
                rows = zip(read, waiting).map { row, item in
                    var row = row
                    row.note = .init(symbol: "clock", text: SnoozeProposals.returns(item.until.date))
                    return row
                }
            }
        } catch { if !Task.isCancelled { model.actions.fail(error) } }
    }
}
