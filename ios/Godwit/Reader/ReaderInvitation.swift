import EventKitUI
import GodwitKit
import SwiftUI

/// A calendar invitation above its mail, as Mail shows one: when, where, who,
/// and the answer. Its first reading may fetch the calendar part.
struct ReaderInvitation: View {
    let mail: ReaderMail
    let openLink: (URL) -> Void
    @Environment(AppModel.self) private var model
    @State private var invite: Core.Invitation?
    @State private var state = Loading.loading
    /// The answer on its way to the engine.
    @State private var sending: String?
    /// An answer that waits for the user's look at where it goes.
    @State private var asks: Ask?
    @State private var writes = false
    /// The answer with a note, until the note's sheet is gone: iOS shows no question while one closes.
    @State private var noted: Ask?
    @State private var adds = false
    @State private var showsGuests = false
    @ScaledMetric(relativeTo: .title2) private var leaf = 50

    private enum Loading { case loading, read, failed }
    private struct Ask { var answer: String; var note: String }

    var body: some View {
        VStack(spacing: 0) { // one view whatever it shows, so that the task below runs once
            switch state {
            case .loading: card(Self.blank).redacted(reason: .placeholder).disabled(true).accessibilityLabel("Chargement de l'invitation")
            case .failed:
                ReaderNotice(icon: "calendar", color: .secondary) {
                    Text("L'invitation n'a pas pu être chargée.").font(.subheadline)
                    Spacer()
                    Button("Réessayer") { Task { await load() } }.font(.subheadline)
                }
            case .read: if let invite { card(invite) }
            }
        }
        // An answer that left, was taken back or failed changed the outbox.
        .task(id: model.draftChanges) { await load() }
        .confirmationDialog("Répondre à cette invitation ?", isPresented: Binding { asks != nil } set: { if !$0 { asks = nil } }, titleVisibility: .visible, presenting: asks) { ask in
            Button("Envoyer la réponse") { send(ask.answer, note: ask.note, sure: true) }
            Button("Annuler", role: .cancel) {}
        } message: { _ in Text("Votre réponse part à \(invite?.organizer.email ?? ""), qui saura que vous lisez ce message.") }
        .sheet(isPresented: $writes, onDismiss: {
            guard let given = noted else { return }
            noted = nil
            answer(given.answer, note: given.note)
        }) {
            InvitationNote(answer: ["accepted", "tentative", "declined"].first { $0 == invite?.status } ?? "accepted") { noted = Ask(answer: $0, note: $1) }
        }
        .sheet(isPresented: $adds) {
            if let invite { CalendarEditor(invite: invite) { added($0) }.ignoresSafeArea() }
        }
        #if DEBUG
        .onChange(of: state == .read, initial: true) { if invite != nil { Demo.invitation = { adds = true } } }
        #endif
    }

    private func load() async {
        do {
            invite = try await model.engine.getInvitation(messageID: mail.id, lang: "fr")
            state = .read
        } catch {
            // What shows is still true.
            if invite == nil, !Task.isCancelled, !(error is CancellationError) { state = .failed }
        }
    }

    // MARK: The card

    private func card(_ invite: Core.Invitation) -> some View {
        let words = InvitationWords(invite)
        return VStack(alignment: .leading, spacing: 12) {
            if let news = words.news {
                Text(verbatim: news.text).font(.subheadline.weight(.semibold)).foregroundStyle(Self.color(news.tone))
            }
            HStack(alignment: .top, spacing: 12) {
                day(words)
                VStack(alignment: .leading, spacing: 3) {
                    Text(verbatim: words.title).font(.headline).strikethrough(invite.cancelled)
                    Text(verbatim: words.when).font(.subheadline)
                    if let there = words.there { Text(verbatim: there).font(.footnote).foregroundStyle(.secondary) }
                    if invite.zoneUnknown { Text("Fuseau horaire inconnu : vérifiez l'heure.").font(.footnote).foregroundStyle(.orange) }
                    if !invite.recurrence.isEmpty { line("repeat", invite.recurrence) }
                }
                .accessibilityElement(children: .combine)
            }
            VStack(alignment: .leading, spacing: 2) {
                if !invite.location.isEmpty { line("mappin.and.ellipse", invite.location).textSelection(.enabled) }
                join(invite)
                people(invite, words)
            }
            if !invite.comment.isEmpty { Text(verbatim: "« \(invite.comment) »").font(.subheadline).italic() }
            others(invite, words)
            if let warning = words.warning {
                Label { Text(verbatim: warning) } icon: { Image(systemName: "exclamationmark.triangle.fill") }.font(.footnote).foregroundStyle(.orange)
            }
            if words.isEvent { answers(invite, words) }
        }
        .frame(maxWidth: 560, alignment: .leading)
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(14)
        .background(.fill.quaternary, in: .rect(cornerRadius: 14))
    }

    /// The day, as a leaf of a calendar.
    private func day(_ words: InvitationWords) -> some View {
        VStack(spacing: 0) {
            Text(verbatim: words.leaf.month.uppercased()).font(.caption2.weight(.bold)).foregroundStyle(.white).lineLimit(1).minimumScaleFactor(0.7)
                .frame(maxWidth: .infinity).padding(.vertical, 2).background(.red)
            Text(verbatim: words.leaf.day).font(.title2.weight(.semibold)).lineLimit(1).minimumScaleFactor(0.7).padding(.vertical, 4)
        }
        .frame(width: leaf)
        .background(Color(.systemBackground))
        .clipShape(.rect(cornerRadius: 9))
        .overlay { RoundedRectangle(cornerRadius: 9).strokeBorder(.separator, lineWidth: 0.5) }
        .accessibilityHidden(true)
    }

    private func line(_ symbol: String, _ text: String) -> some View {
        Label { Text(verbatim: text) } icon: { Image(systemName: symbol).foregroundStyle(.secondary) }
            .font(.subheadline).labelStyle(InvitationLine())
    }

    /// The link to the meeting, with the host that it goes to.
    @ViewBuilder private func join(_ invite: Core.Invitation) -> some View {
        if !invite.cancelled, let url = URL(string: invite.link), !invite.linkHost.isEmpty {
            Button { openLink(url) } label: {
                Label {
                    HStack(alignment: .firstTextBaseline, spacing: 6) {
                        Text("Rejoindre").fontWeight(.semibold)
                        Text(verbatim: invite.linkHost).font(.footnote).foregroundStyle(.secondary).lineLimit(1)
                    }
                } icon: { Image(systemName: "video") }
                    .font(.subheadline).labelStyle(InvitationLine()).frame(minHeight: 44).contentShape(.rect)
            }
            .buttonStyle(.borderless)
        }
    }

    @ViewBuilder private func people(_ invite: Core.Invitation, _ words: InvitationWords) -> some View {
        if !["REPLY", "COUNTER"].contains(invite.method) {
            if let organizer = words.organizer { line("person", organizer) }
            if let guests = words.guests {
                Button { withAnimation(.snappy) { showsGuests.toggle() } } label: {
                    Label {
                        HStack(spacing: 4) {
                            Text(verbatim: guests).multilineTextAlignment(.leading)
                            Image(systemName: "chevron.down").imageScale(.small).rotationEffect(.degrees(showsGuests ? 180 : 0))
                        }
                    } icon: { Image(systemName: "person.2") }
                        .font(.subheadline).foregroundStyle(.secondary).labelStyle(InvitationLine()).frame(minHeight: 44).contentShape(.rect)
                }
                .buttonStyle(.plain)
                .accessibilityHint(showsGuests ? "Masque les invités" : "Affiche les invités")
                if showsGuests {
                    ForEach(Array(invite.attendees.enumerated()), id: \.offset) { _, guest in
                        let look = Self.look(words.status(of: guest))
                        Label {
                            Text(verbatim: guest.name.isEmpty ? guest.email : guest.name)
                        } icon: { Image(systemName: guest.resource ? "building.2" : look.symbol).foregroundStyle(look.color).accessibilityLabel(look.name) }
                            .font(.footnote).labelStyle(InvitationLine()).padding(.leading, 26).accessibilityElement(children: .combine)
                    }
                }
            }
        }
    }

    /// The other events of the file, as the flight back.
    @ViewBuilder private func others(_ invite: Core.Invitation, _ words: InvitationWords) -> some View {
        ForEach(Array(invite.others.prefix(3).enumerated()), id: \.offset) { _, other in
            VStack(alignment: .leading, spacing: 2) {
                Text(verbatim: other.summary).font(.subheadline.weight(.semibold))
                Text(verbatim: words.when(other)).font(.footnote).foregroundStyle(.secondary)
            }
            .accessibilityElement(children: .combine)
        }
        if invite.others.count > 3 {
            Text(verbatim: ReaderWords.count(invite.others.count - 3, "autre événement", "autres événements")).font(.footnote).foregroundStyle(.secondary)
        }
    }

    // MARK: The answer

    @ViewBuilder private func answers(_ invite: Core.Invitation, _ words: InvitationWords) -> some View {
        if let answered = words.answered { Text(verbatim: answered).font(.footnote).foregroundStyle(.secondary) }
        if words.canAnswer {
            ViewThatFits(in: .horizontal) {
                HStack(spacing: 8) { choices(invite) }
                VStack(spacing: 8) { choices(invite) }
            }
            .disabled(sending != nil)
        }
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 20) { extras(words) }
            VStack(alignment: .leading, spacing: 0) { extras(words) }
        }
        .font(.subheadline).buttonStyle(.borderless)
    }

    private func choices(_ invite: Core.Invitation) -> some View {
        ForEach([("accepted", "Accepter"), ("tentative", "Peut-être"), ("declined", "Refuser")], id: \.0) { answer, name in
            let chosen = invite.status == answer
            Button { self.answer(answer) } label: {
                HStack(spacing: 4) {
                    if sending == answer { ProgressView().controlSize(.small) } else if chosen { Image(systemName: "checkmark").imageScale(.small) }
                    Text(verbatim: name).lineLimit(1).fixedSize()
                }
                .font(.subheadline.weight(chosen ? .semibold : .medium)).frame(maxWidth: .infinity, minHeight: 32)
            }
            .buttonStyle(.bordered).buttonBorderShape(.capsule).tint(chosen ? Self.look(answer).color : .accentColor)
            .accessibilityAddTraits(chosen ? .isSelected : [])
        }
    }

    @ViewBuilder private func extras(_ words: InvitationWords) -> some View {
        Button("Ajouter au calendrier", systemImage: "calendar.badge.plus") { adds = true }.frame(minHeight: 44)
        if words.canAnswer { Button("Répondre avec un mot…", systemImage: "square.and.pencil") { writes = true }.frame(minHeight: 44) }
    }

    private func answer(_ answer: String, note: String = "") {
        guard let invite, sending == nil else { return }
        if invite.status == answer, note.isEmpty, invite.answer?.status == answer, invite.answer?.state != "failed" { return }
        if invite.warning.isEmpty { send(answer, note: note, sure: false) } else { asks = Ask(answer: answer, note: note) }
    }

    private func send(_ answer: String, note: String, sure: Bool) {
        guard let invite else { return }
        sending = answer
        Task {
            defer { sending = nil }
            do {
                let given = try await model.engine.answerInvitation(messageID: mail.id, answer: answer, note: note, organizer: sure ? invite.organizer.email : "")
                await load()
                await Outgoing.answered(given, model: model)
            } catch { if let why = MailActions.explain(error) { model.actions.failure = why } }
        }
    }

    private func added(_ saved: Bool) {
        adds = false
        guard saved, let invite, !invite.recurrence.isEmpty, CalendarRule(invite.rule) == nil else { return }
        model.actions.show(.init(text: "Ajouté sans sa répétition : réglez-la dans le calendrier"))
    }

    private static func look(_ status: String) -> (symbol: String, color: Color, name: LocalizedStringKey) {
        switch status {
        case "accepted": ("checkmark.circle.fill", .green, "A accepté")
        case "tentative": ("questionmark.circle.fill", .orange, "Peut-être")
        case "declined": ("xmark.circle.fill", .red, "A refusé")
        default: ("circle.dotted", .secondary, "Sans réponse")
        }
    }

    private static func color(_ tone: InvitationWords.Tone) -> Color {
        switch tone {
        case .good: .green
        case .warning: .orange
        case .bad: .red
        case .info: .secondary
        }
    }

    /// What the card shows greyed while it loads, so that the mail under it does not jump.
    private static let blank: Core.Invitation = {
        var i = Core.Invitation()
        (i.method, i.summary, i.location, i.canAnswer, i.mine, i.status) = ("REQUEST", "Une réunion", "Une adresse en ville", true, "-", "needs-action")
        (i.start, i.end, i.organizer.name) = (GoTime(.now + 86_400), GoTime(.now + 90_000), "Une personne")
        return i
    }()
}

/// An icon of one width, so that the texts line up.
private struct InvitationLine: LabelStyle {
    @ScaledMetric(relativeTo: .subheadline) private var width = 20
    func makeBody(configuration: Configuration) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 6) { configuration.icon.frame(width: width); configuration.title }
    }
}

/// The answer with a word for the organizer.
private struct InvitationNote: View {
    @State var answer: String
    let send: (String, String) -> Void
    @Environment(\.dismiss) private var dismiss
    @State private var note = ""
    @FocusState private var isWriting: Bool

    var body: some View {
        NavigationStack {
            Form {
                Picker("Réponse", selection: $answer) {
                    Text("Accepter").tag("accepted")
                    Text("Peut-être").tag("tentative")
                    Text("Refuser").tag("declined")
                }
                .pickerStyle(.segmented).listRowBackground(Color.clear).listRowInsets(.init())
                TextField("Un mot pour l'organisateur", text: $note, axis: .vertical).lineLimit(3...8).focused($isWriting)
            }
            .navigationTitle("Répondre").navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Annuler", role: .cancel) { dismiss() } }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Envoyer") {
                        dismiss()
                        // core's MaxInvitationNote
                        send(answer, String(note.trimmingCharacters(in: .whitespacesAndNewlines).prefix(2000)))
                    }
                }
            }
        }
        .presentationDetents([.medium])
        .onAppear { isWriting = true }
    }
}

/// iOS's own editor of a new event, filled in. It runs outside the app, so it
/// needs no access to the calendar (iOS 17).
private struct CalendarEditor: UIViewControllerRepresentable {
    let invite: Core.Invitation
    /// Whether the user kept the event.
    let done: (Bool) -> Void

    func makeCoordinator() -> Coordinator { Coordinator(done: done) }

    func makeUIViewController(context: Context) -> EKEventEditViewController {
        let editor = EKEventEditViewController(), store = context.coordinator.store
        let event = EKEvent(eventStore: store), words = InvitationWords(invite)
        event.title = words.title
        event.location = invite.location.isEmpty ? nil : invite.location
        event.isAllDay = invite.allDay
        (event.startDate, event.endDate) = words.span
        if !invite.allDay, !invite.zone.isEmpty { event.timeZone = TimeZone(identifier: invite.zone) }
        event.notes = invite.description.isEmpty ? nil : invite.description
        event.url = URL(string: invite.link)
        if let rule = words.rule { event.addRecurrenceRule(EKRecurrenceRule(rule)) }
        (editor.eventStore, editor.event) = (store, event)
        editor.editViewDelegate = context.coordinator
        return editor
    }

    func updateUIViewController(_ editor: EKEventEditViewController, context: Context) {}

    final class Coordinator: NSObject, EKEventEditViewDelegate {
        let store = EKEventStore()
        let done: (Bool) -> Void
        init(done: @escaping (Bool) -> Void) { self.done = done }
        func eventEditViewController(_ controller: EKEventEditViewController, didCompleteWith action: EKEventEditViewAction) { done(action == .saved) }
    }
}

private extension EKRecurrenceRule {
    convenience init(_ rule: CalendarRule) {
        let frequency: EKRecurrenceFrequency = switch rule.frequency {
        case .daily: .daily
        case .weekly: .weekly
        case .monthly: .monthly
        case .yearly: .yearly
        }
        let end = rule.until.map(EKRecurrenceEnd.init(end:)) ?? rule.count.map(EKRecurrenceEnd.init(occurrenceCount:))
        func numbers(_ list: [Int]) -> [NSNumber]? { list.isEmpty ? nil : list.map(NSNumber.init(value:)) }
        let days = rule.days.compactMap { d in EKWeekday(rawValue: d.weekday).map { EKRecurrenceDayOfWeek($0, weekNumber: d.week) } }
        self.init(recurrenceWith: frequency, interval: rule.interval, daysOfTheWeek: days.isEmpty ? nil : days, daysOfTheMonth: numbers(rule.monthDays),
                  monthsOfTheYear: numbers(rule.months), weeksOfTheYear: nil, daysOfTheYear: nil, setPositions: numbers(rule.positions), end: end)
    }
}
