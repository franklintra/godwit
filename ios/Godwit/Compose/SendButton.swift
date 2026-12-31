import GodwitKit
import SwiftUI

/// The arrow: a tap sends, a long press offers the times of Send later.
struct SendButton: View {
    let session: DraftSession
    /// Sends now (nil) or at a time.
    let send: (Date?) -> Void
    @Binding var isPicking: Bool

    var body: some View {
        Menu {
            Button("Envoyer maintenant", systemImage: "paperplane") { send(nil) }
            Section {
                let scheduled = session.draft.scheduledFor
                if !scheduled.isZero, scheduled.date > .now {
                    Button("Reprogrammer : \(scheduled.date.formatted(date: .abbreviated, time: .shortened))", systemImage: "clock.arrow.circlepath") { send(scheduled.date) }
                }
                ForEach(SendTime.presets(now: .now), id: \.self) { preset in
                    switch preset {
                    case .tonight(let at): Button("Envoyer ce soir à \(hour(at))", systemImage: "moon") { send(at) }
                    case .tomorrow(let at): Button("Envoyer demain à \(hour(at))", systemImage: "sunrise") { send(at) }
                    }
                }
                Button("Envoyer plus tard…", systemImage: "calendar") { isPicking = true }
            }
        } label: {
            if session.isSending { ProgressView() } else { Label("Envoyer", systemImage: "arrow.up") }
        } primaryAction: {
            send(nil)
        }
        .menuStyle(.button)
        .buttonStyle(.glassProminent)
        .disabled(session.phase != .ready || session.isLocked || session.recipients.isEmpty && session.typed.values.allSatisfy(\.isEmpty))
        .accessibilityHint("Touchez longuement pour envoyer plus tard")
    }

    private func hour(_ date: Date) -> String { date.formatted(date: .omitted, time: .shortened) }
}

/// Any other time.
struct SendLaterSheet: View {
    let pick: (Date) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var date: Date

    init(start: GoTime, pick: @escaping (Date) -> Void) {
        self.pick = pick
        _date = State(initialValue: !start.isZero && start.date > .now ? start.date : SendTime.next(after: .now))
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    DatePicker("Date et heure", selection: $date, in: Date.now..., displayedComponents: [.date, .hourAndMinute]).datePickerStyle(.graphical)
                } footer: {
                    Text("Le message part à l'heure prévue si Godwit est ouvert, sinon à sa prochaine ouverture.")
                }
            }
            .navigationTitle("Envoyer plus tard")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Annuler", role: .cancel) { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Programmer") {
                        dismiss()
                        pick(date)
                    }
                    .disabled(date <= .now)
                }
            }
        }
        .presentationDetents([.large])
    }
}
