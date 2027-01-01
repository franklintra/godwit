import GodwitKit
import SwiftUI
import UserNotifications

/// The mail that waits (core/snooze.go, ADR 0076): what « En attente » lists,
/// which conversations came back, and the notification of each return.
@MainActor @Observable
final class Snoozes {
    static let shared = Snoozes()

    /// The next to return first.
    private(set) var waiting: [Core.SnoozedThread] = []
    /// It was read once.
    private(set) var isLoaded = false
    private(set) var problem: String?
    private var returns: SnoozeReturns {
        didSet { if returns != oldValue { UserDefaults.standard.set(try? JSONEncoder().encode(returns), forKey: Self.key) } }
    }

    @ObservationIgnored private let refresher = Refresher()
    @ObservationIgnored private let planner = Refresher()
    @ObservationIgnored private var soon: Task<Void, Never>?
    private static let key = "snoozeReturns"
    private var model: AppModel { .shared }

    private init() {
        returns = UserDefaults.standard.data(forKey: Self.key).flatMap { try? JSONDecoder().decode(SnoozeReturns.self, from: $0) } ?? SnoozeReturns()
    }

    /// Until when a conversation waits, nil for one that does not.
    func until(_ thread: Int) -> Date? { waiting.first { $0.thread.id == thread }?.until.date }
    /// A conversation came back and was not opened since.
    func isBack(_ thread: Int) -> Bool { returns.back[thread] != nil }

    /// The user opened it.
    func seen(_ thread: Int) {
        guard isBack(thread) else { return }
        returns.seen(thread)
        UNUserNotificationCenter.current().removeDeliveredNotifications(withIdentifiers: [Self.name(thread)])
    }

    // MARK: Following the engine

    func take(_ event: Core.Event) {
        // The server can refuse after the row has left: the mail is back already.
        if event.type == "snoozed.changed", !event.error.isEmpty {
            model.actions.failure = "Le serveur a refusé de mettre un message en attente. Il est de retour dans la boîte de réception."
        }
        switch event.type {
        // The words of a row can change too, and a conversation that waits can be deleted.
        case "snoozed.changed", "messages.changed", "message.received", "events.dropped":
            guard soon == nil else { return }
            soon = Task {
                try? await Task.sleep(for: .milliseconds(300))
                soon = nil
                await refresh()
            }
        default: break
        }
    }

    func refresh() async {
        guard model.state == .ready else { return }
        await refresher.run { await self.read() }
        await plan()
    }

    private func read() async {
        do {
            let now = try await model.engine.snoozed()
            if now != waiting { withAnimation { waiting = now } }
            returns.take(Dictionary(now.map { ($0.thread.id, $0.until.date) }) { a, _ in a })
            problem = nil
        } catch { problem = MailActions.explain(error) }
        isLoaded = true
    }

    // MARK: Notifications

    /// iOS asks the user once, the first time a mail is put off.
    func allow() async {
        let center = UNUserNotificationCenter.current()
        guard await Self.authorization() == .notDetermined else { return }
        _ = try? await center.requestAuthorization(options: [.alert, .badge, .sound])
        await plan()
    }

    /// The user refused the notifications: a return would come without a word.
    static func areRefused() async -> Bool { await authorization() == .denied }

    /// Makes the notifications planned those of the mail that waits. The engine
    /// can be suspended at the time, and brings the mail back when the app opens.
    func plan() async { await planner.run { await self.planOnce() } }

    private func planOnce() async {
        // Without an answer of the engine, what is planned stays.
        guard isLoaded, problem == nil else { return }
        let shows = model.settings.notifyPreview
        let words = Dictionary(waiting.map { ($0.thread.id, Self.words($0.thread, shows: shows)) }) { a, _ in a }
        let wanted = waiting.map { (thread: $0.thread.id, until: $0.until.date, text: words[$0.thread.id]?.joined(separator: "\n") ?? "") }
        let todo = SnoozeAlerts.plan(wanted: wanted, planned: await Self.planned())
        let center = UNUserNotificationCenter.current()
        center.removePendingNotificationRequests(withIdentifiers: todo.remove.map(Self.name))
        // A conversation put off again: its last return is old news.
        center.removeDeliveredNotifications(withIdentifiers: waiting.filter { $0.until.date > .now }.map { Self.name($0.thread.id) })
        for item in wanted where todo.add.contains(item.thread) {
            let content = UNMutableNotificationContent(), text = words[item.thread] ?? []
            (content.title, content.subtitle, content.body, content.sound) = (text[0], text[1], text[2], .default)
            content.userInfo = [MailNotification.thread: item.thread, "until": item.until.timeIntervalSince1970, "text": item.text]
            // An instant, wherever the user is by then.
            var calendar = Calendar(identifier: .gregorian)
            calendar.timeZone = .gmt
            var moment = calendar.dateComponents([.year, .month, .day, .hour, .minute, .second], from: item.until)
            (moment.calendar, moment.timeZone) = (calendar, .gmt)
            let trigger = UNCalendarNotificationTrigger(dateMatching: moment, repeats: false)
            try? await center.add(UNNotificationRequest(identifier: Self.name(item.thread), content: content, trigger: trigger))
        }
    }

    /// The title, the subtitle and the text; without a name when the user wants none shown.
    private static func words(_ thread: Core.ThreadSummary, shows: Bool) -> [String] {
        guard shows else { return ["Un message est de retour", "", "Il attendait dans Godwit."] }
        return [SystemServices.name(of: thread.from), thread.subject.isEmpty ? "(Sans objet)" : thread.subject, "De retour dans la boîte de réception."]
    }

    private static func name(_ thread: Int) -> String { "snooze-\(thread)" }

    private nonisolated static func authorization() async -> UNAuthorizationStatus {
        await UNUserNotificationCenter.current().notificationSettings().authorizationStatus
    }

    private nonisolated static func planned() async -> [Int: (until: Date, text: String)] {
        var out: [Int: (until: Date, text: String)] = [:]
        for request in await UNUserNotificationCenter.current().pendingNotificationRequests() where request.identifier.hasPrefix("snooze-") {
            let info = request.content.userInfo
            guard let thread = info[MailNotification.thread] as? Int, let until = info["until"] as? Double else { continue }
            out[thread] = (Date(timeIntervalSince1970: until), info["text"] as? String ?? "")
        }
        return out
    }
}

extension Mailbox {
    /// The mail that waits: the engine lists it apart (Engine.snoozed).
    static let snoozed = Mailbox.unified("snoozed")
}
