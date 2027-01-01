import GodwitKit
import SwiftUI

/// « Mettre en attente » : when the mail comes back, each time with its exact hour.
struct SnoozeSheet: View {
    /// Until when it waits already; nil for mail of the inbox.
    var until: Date?
    let choose: (Date) -> Void
    @Environment(AppModel.self) private var model
    @Environment(\.dismiss) private var dismiss
    @State private var now = Date.now
    /// The engine's, the same as on the Mac.
    @State private var times: [Core.SnoozeTime] = []
    @State private var picks = false
    @State private var picked = Date.now
    @State private var isSilent = false

    var body: some View {
        NavigationStack {
            List {
                Section {
                    ForEach(times, id: \.kind) { time in
                        Button { take(time.at.date) } label: {
                            Label {
                                HStack {
                                    Text(verbatim: time.label).foregroundStyle(Color.primary)
                                    Spacer(minLength: 8)
                                    Text(verbatim: SnoozeWords.when(time.at.date, now: now)).foregroundStyle(.secondary).monospacedDigit()
                                }
                            } icon: { Image(systemName: Self.symbol(time.kind)) }
                        }
                    }
                    Button { withAnimation { picks.toggle() } } label: {
                        Label { Text("Choisir…").foregroundStyle(Color.primary) } icon: { Image(systemName: "calendar.badge.clock") }
                    }
                    if picks {
                        DatePicker("Date et heure", selection: $picked, in: now.addingTimeInterval(60)...)
                            .datePickerStyle(.graphical).labelsHidden().environment(\.locale, ListText.french)
                        Button { take(picked) } label: {
                            Text(verbatim: SnoozeWords.returns(picked, now: now)).fontWeight(.semibold).frame(maxWidth: .infinity)
                        }
                    }
                } header: {
                    if let until { Text(verbatim: SnoozeWords.returns(until, now: now)).textCase(nil) }
                } footer: {
                    Text("La conversation quitte la boîte de réception et y revient à l'heure choisie, non lue.")
                }
                if isSilent {
                    Section {
                        Button("Autoriser les notifications") { PairingUI.openSystemSettings() }
                    } footer: { Text("Elles sont refusées pour Godwit : le message reviendra sans vous prévenir.") }
                }
            }
            .navigationTitle(until == nil ? "Mettre en attente" : "Changer l'heure").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Annuler", role: .cancel) { dismiss() } } }
        }
        .presentationDetents([.medium, .large])
        .onAppear { picked = until.flatMap { $0 > now ? $0 : nil } ?? now.addingTimeInterval(24 * 3600) }
        .task { await offer() }
        .task { isSilent = await Snoozes.areRefused() }
    }

    private func offer() async {
        do {
            times = try await model.engine.snoozeTimes(zone: TimeZone.current.identifier, lang: "fr")
            if until == nil, !picks, let tomorrow = times.first(where: { $0.kind == "tomorrow" }) { picked = tomorrow.at.date }
        } catch {
            // Any time can still be chosen.
            if !Task.isCancelled { picks = true }
        }
    }

    /// core.SnoozeTime's kinds.
    private static func symbol(_ kind: String) -> String {
        switch kind {
        case "later": "clock"
        case "tomorrow": "sun.max"
        case "weekend": "sofa"
        default: "calendar"
        }
    }

    private func take(_ date: Date) {
        dismiss()
        // The sheet can stay open past a time it offers.
        choose(max(date, Date.now.addingTimeInterval(60)))
    }
}
